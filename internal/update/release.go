package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/wailsapp/wails/v3/pkg/updater"
)

const (
	updateRepository = "dbwodlf3/Syncworking"
	updateAPI        = "https://api.github.com/repos/" + updateRepository + "/releases/latest"
	updateDownloads  = "https://github.com/" + updateRepository + "/releases/download/"
	updateNotes      = "https://github.com/" + updateRepository + "/releases/tag/"
	maxReleaseBytes  = 2 << 20
	maxPatchBytes    = 128 << 20

	// A download may take as long as it needs while bytes keep arriving. One
	// that stalls would hold up every later check.
	stallLimit = time.Minute
)

var errStalled = errors.New("the update download stopped arriving")

var releaseTagPattern = regexp.MustCompile(`^v(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,2})\.(0|[1-9][0-9]{0,4})$`)

func releaseVersionParts(tag string) ([]int, bool) {
	parts := releaseTagPattern.FindStringSubmatch(tag)
	if parts == nil {
		return nil, false
	}
	major, _ := strconv.Atoi(parts[1])
	minor, _ := strconv.Atoi(parts[2])
	patch, _ := strconv.Atoi(parts[3])
	return []int{major, minor, patch}, major <= 255 && minor <= 255 && patch <= 65535
}

// A locally distributed preview follows releases newer than its published
// baseline. Remote release tags and asset names still use the strict format.
func installedVersionParts(version string) ([]int, bool) {
	return releaseVersionParts(strings.TrimSuffix(version, "+preview"))
}

func patchName(tag string) string { return "Syncworking-" + tag + "-windows-amd64.exe" }

// GitHub supplies each uploaded asset's SHA-256 in its HTTPS release API.
// Use only the exact executable in this repository and bind the staged bytes
// to that digest, independently of the CDN serving the download.
type githubReleases struct {
	client  *http.Client
	cache   string
	arrived func(percent int) // Follows a download.
}

func (githubReleases) Name() string { return "GitHub Releases" }

func releaseRedirect(req *http.Request, via []*http.Request) error {
	host := req.URL.Host
	if len(via) == 0 || len(via) > 4 || via[0].URL.Host != "github.com" ||
		req.URL.Scheme != "https" || req.URL.User != nil ||
		(host != "github.com" && host != "release-assets.githubusercontent.com" && host != "objects.githubusercontent.com") {
		return errors.New("unexpected GitHub release redirect")
	}
	return nil
}

func (p githubReleases) Check(ctx context.Context, req updater.CheckRequest) (*updater.Release, error) {
	current, known := installedVersionParts(req.CurrentVersion)
	if !known || req.Platform != "windows" || req.Arch != "amd64" {
		return nil, errors.New("a versioned Windows x64 build is required")
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, updateAPI, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	request.Header.Set("User-Agent", "Syncworking")
	response, err := p.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("GitHub release lookup returned HTTP %d", response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReleaseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxReleaseBytes {
		return nil, errors.New("GitHub release response is too large")
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name, State, Digest string
			URL                 string `json:"browser_download_url"`
			Size                int64
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return nil, err
	}
	latest, valid := releaseVersionParts(release.Tag)
	if !valid || release.Draft || release.Prerelease {
		return nil, errors.New("GitHub returned an invalid stable release")
	}
	if slices.Compare(latest, current) <= 0 {
		return nil, nil
	}
	name := patchName(release.Tag)
	for _, asset := range release.Assets {
		if asset.Name != name || asset.URL != updateDownloads+release.Tag+"/"+name || asset.State != "uploaded" {
			continue
		}
		raw, ok := strings.CutPrefix(asset.Digest, "sha256:")
		digest, err := hex.DecodeString(raw)
		if !ok || err != nil || len(digest) != sha256.Size || asset.Size <= 0 || asset.Size > maxPatchBytes {
			return nil, errors.New("invalid Windows update size or SHA-256")
		}
		return &updater.Release{
			Version:      release.Tag,
			Artifact:     updater.Artifact{Filename: name, Filetype: "exe", Size: asset.Size, Platform: "windows", Arch: "amd64"},
			Verification: &updater.Verification{DigestAlgo: "sha256", Digest: digest},
		}, nil
	}
	return nil, errors.New("the release has no Windows x64 application update")
}

func (p githubReleases) Download(ctx context.Context, rel *updater.Release, dst io.Writer, report func(written, total int64)) error {
	if rel == nil || rel.Verification == nil || rel.Verification.DigestAlgo != "sha256" || len(rel.Verification.Digest) != sha256.Size {
		return errors.New("missing Windows update SHA-256")
	}
	if _, valid := releaseVersionParts(rel.Version); !valid || rel.Artifact.Filename != patchName(rel.Version) ||
		rel.Artifact.Size <= 0 || rel.Artifact.Size > maxPatchBytes {
		return errors.New("invalid Windows update")
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	stall := time.AfterFunc(stallLimit, func() { cancel(errStalled) })
	defer stall.Stop()
	err := p.fetch(ctx, rel, &meter{Writer: dst, wrote: func(total int64) {
		stall.Reset(stallLimit)
		report(total, rel.Artifact.Size)
		p.arrived(int(100 * total / rel.Artifact.Size))
	}})
	if err != nil && ctx.Err() != nil {
		return context.Cause(ctx)
	}
	return err
}

// meter reports the total after every write.
type meter struct {
	io.Writer
	total int64
	wrote func(total int64)
}

func (m *meter) Write(p []byte) (int, error) {
	n, err := m.Writer.Write(p)
	m.total += int64(n)
	m.wrote(m.total)
	return n, err
}

func (p githubReleases) fetch(ctx context.Context, rel *updater.Release, dst io.Writer) error {
	// The expected digest comes from this launch's official release lookup. A
	// stale or damaged cache falls back to a fresh download.
	if verifyStaged(p.cache, rel) == nil {
		file, err := os.Open(p.cache)
		if err != nil {
			return err
		}
		defer file.Close()
		_, err = io.Copy(dst, io.LimitReader(file, rel.Artifact.Size+1))
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, updateDownloads+rel.Version+"/"+patchName(rel.Version), nil)
	if err != nil {
		return err
	}
	request.Header.Set("User-Agent", "Syncworking")
	response, err := p.client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return fmt.Errorf("GitHub update download returned HTTP %d", response.StatusCode)
	}
	// The Wails staging writer verifies the digest. Bound the stream even if a
	// server omits or misreports the content length.
	size, err := io.Copy(dst, io.LimitReader(response.Body, rel.Artifact.Size+1))
	if err == nil && size != rel.Artifact.Size {
		return errors.New("Windows update download size mismatch")
	}
	return err
}
