package update

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

type releaseTestTransport func(*http.Request) (*http.Response, error)

func (transport releaseTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func fixtureRelease(tag string, data []byte) string {
	name := patchName(tag)
	return fmt.Sprintf(`{"tag_name":%q,"assets":[{"name":%q,"browser_download_url":%q,"state":"uploaded","size":%d,"digest":"sha256:%x"}]}`,
		tag, name, updateDownloads+tag+"/"+name, len(data), sha256.Sum256(data))
}

func TestWindowsReleaseSelection(t *testing.T) {
	body := fixtureRelease("v1.10.0", []byte("test payload"))
	for _, tc := range []struct {
		name, current, body string
		code                int
		want                string // tag, empty for up-to-date, or "error"
	}{
		{"newer", "v1.9.2", body, 200, "v1.10.0"},
		{"unversioned build", "", body, 200, "error"},
		{"preview receives next stable", "v1.9.2+preview", body, 200, "v1.10.0"},
		{"preview keeps its baseline", "v1.10.0+preview", body, 200, ""},
		{"remote preview excluded", "v1.9.2", fixtureRelease("v1.10.0+preview", []byte("preview")), 200, "error"},
		{"same version", "v1.10.0", body, 200, ""},
		{"older release", "v1.11.0", body, 200, ""},
		{"wrong repository", "v1.0.0", strings.Replace(body, "/Syncworking/releases", "/other/releases", 1), 200, "error"},
		{"unexpected host", "v1.0.0", strings.Replace(body, "github.com/", "github.com.example.org/", 1), 200, "error"},
		{"wrong architecture", "v1.0.0", strings.ReplaceAll(body, "amd64", "arm64"), 200, "error"},
		{"installer", "v1.0.0", strings.ReplaceAll(body, ".exe", ".msi"), 200, "error"},
		{"incomplete upload", "v1.0.0", strings.Replace(body, "uploaded", "starter", 1), 200, "error"},
		{"missing digest", "v1.0.0", strings.Replace(body, "digest", "ignored", 1), 200, "error"},
		{"wrong digest", "v1.0.0", strings.Replace(body, "sha256:", "sha256:zz", 1), 200, "error"},
		{"oversized asset", "v1.0.0", strings.Replace(body, `"size":12`, `"size":200000000`, 1), 200, "error"},
		{"prerelease", "v1.0.0", `{"tag_name":"v1.10.0","prerelease":true}`, 200, "error"},
		{"draft", "v1.0.0", `{"tag_name":"v1.10.0","draft":true}`, 200, "error"},
		{"invalid tag", "v1.0.0", `{"tag_name":"v1.10.0/../unexpected"}`, 200, "error"},
		{"invalid installer version", "v1.0.0", `{"tag_name":"v1.10.65536"}`, 200, "error"},
		{"no release", "v1.0.0", "", 404, ""},
		{"unexpected redirect", "v1.0.0", "", 302, "error"},
		{"rate limited", "v1.0.0", "", 429, "error"},
		{"oversized response", "v1.0.0", body + strings.Repeat(" ", maxReleaseBytes), 200, "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := githubReleases{client: &http.Client{Transport: releaseTestTransport(func(r *http.Request) (*http.Response, error) {
				if r.URL.String() != updateAPI || r.Method != http.MethodGet {
					t.Fatal(r.URL)
				}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}}
			rel, err := p.Check(t.Context(), updater.CheckRequest{CurrentVersion: tc.current, Platform: "windows", Arch: "amd64"})
			if tc.want == "error" {
				if err == nil || rel != nil {
					t.Fatalf("accepted release: %+v", rel)
				}
			} else if err != nil || (tc.want == "") != (rel == nil) || rel != nil && rel.Version != tc.want {
				t.Fatalf("release = %+v, %v", rel, err)
			}
		})
	}
}

func TestUpdateDownloadBoundaries(t *testing.T) {
	digest := sha256.Sum256([]byte("abc"))
	rel := &updater.Release{Version: "v1.2.3", Artifact: updater.Artifact{Filename: patchName("v1.2.3"), Size: 3},
		Verification: &updater.Verification{DigestAlgo: "sha256", Digest: digest[:]}}
	for _, payload := range []string{"abc", "ab", "abcd"} {
		var output bytes.Buffer
		p := githubReleases{client: &http.Client{Transport: releaseTestTransport(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != updateDownloads+rel.Version+"/"+rel.Artifact.Filename {
				t.Fatal(r.URL)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload))}, nil
		})}}
		err := p.Download(context.Background(), rel, &output, nil)
		if (err == nil) != (payload == "abc") {
			t.Fatalf("payload %q: %v", payload, err)
		}
	}
	start, _ := http.NewRequest(http.MethodGet, updateDownloads, nil)
	for _, tc := range []struct {
		url     string
		allowed bool
	}{
		{"https://release-assets.githubusercontent.com/download", true},
		{"http://release-assets.githubusercontent.com/download", false},
		{"https://github.com.example.org/download", false},
		{"https://example@github.com/download", false},
	} {
		dst, _ := http.NewRequest(http.MethodGet, tc.url, nil)
		if (releaseRedirect(dst, []*http.Request{start}) == nil) != tc.allowed {
			t.Fatal(tc.url)
		}
	}
}
