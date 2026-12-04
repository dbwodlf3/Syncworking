package main

import (
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

type releaseTestTransport func(*http.Request) (*http.Response, error)

func (transport releaseTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestCheckGitHubUpdate(t *testing.T) {
	const body = `{"tag_name":"v1.10.0","assets":[{"name":"Syncworking-v1.10.0-windows-amd64.msi","browser_download_url":"https://github.com/dbwodlf3/Syncworking/releases/download/v1.10.0/Syncworking-v1.10.0-windows-amd64.msi","state":"uploaded","size":1024}]}`
	for _, test := range []struct {
		name, current, body, want string
		code                      int
	}{
		{"newer", "v1.9.2", body, "available", 200},
		{"unversioned build", "", body, "available", 200},
		{"same version", "v1.10.0", body, "upToDate", 200},
		{"older release", "v1.11.0", body, "upToDate", 200},
		{"wrong repository", "v1.0.0", strings.Replace(body, "/Syncworking/releases", "/other/releases", 1), "noInstaller", 200},
		{"unexpected host", "v1.0.0", strings.Replace(body, "github.com/", "github.com.example.org/", 1), "noInstaller", 200},
		{"wrong architecture", "v1.0.0", strings.ReplaceAll(body, "amd64", "arm64"), "noInstaller", 200},
		{"incomplete upload", "v1.0.0", strings.Replace(body, "uploaded", "starter", 1), "noInstaller", 200},
		{"prerelease", "v1.0.0", `{"tag_name":"v1.10.0","prerelease":true}`, "", 200},
		{"draft", "v1.0.0", `{"tag_name":"v1.10.0","draft":true}`, "", 200},
		{"invalid tag", "v1.0.0", `{"tag_name":"v1.10.0/../unexpected"}`, "", 200},
		{"invalid installer version", "v1.0.0", `{"tag_name":"v1.10.65536"}`, "", 200},
		{"no release", "v1.0.0", "", "noRelease", 404},
		{"unexpected redirect", "v1.0.0", "", "", 302},
		{"rate limited", "v1.0.0", "", "", 429},
		{"oversized response", "v1.0.0", body + strings.Repeat(" ", 2<<20), "", 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: releaseTestTransport(func(request *http.Request) (*http.Response, error) {
				if request.Method != http.MethodGet || request.URL.String() != "https://api.github.com/repos/dbwodlf3/Syncworking/releases/latest" {
					return nil, fmt.Errorf("unexpected request: %s %s", request.Method, request.URL)
				}
				return &http.Response{StatusCode: test.code, Body: io.NopCloser(strings.NewReader(test.body))}, nil
			})}
			result, err := checkGitHubUpdate(client, test.current)
			if result.Status != test.want || (err != nil) != (test.want == "") {
				t.Fatalf("checkGitHubUpdate() = %+v, %v; want status %q", result, err, test.want)
			}
			if test.want == "available" && result.Version != "v1.10.0" {
				t.Fatalf("download version = %q; want v1.10.0", result.Version)
			}
		})
	}
}

func TestUpdateDownloadRequiresMatchingCheck(t *testing.T) {
	desktop := &Desktop{}
	if err := desktop.OpenUpdateDownload("v1.10.0"); err == nil {
		t.Fatal("accepted a version before checking")
	}
	desktop.updateTag = "v1.10.0"
	if err := desktop.OpenUpdateDownload("v1.11.0"); err == nil {
		t.Fatal("accepted a version different from the checked release")
	}
}
