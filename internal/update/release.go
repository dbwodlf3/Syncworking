package update

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"time"
)

const updateRepository = "dbwodlf3/Syncworking"
const updateAPI = "https://api.github.com/repos/" + updateRepository + "/releases/latest"
const updateDownloads = "https://github.com/" + updateRepository + "/releases/download/"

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

type Info struct {
	Supported bool
	Version   string
}

type Result struct {
	Status  string
	Version string
}

func Current(version string) Info {
	info := Info{Supported: runtime.GOOS == "windows" && runtime.GOARCH == "amd64"}
	if _, valid := releaseVersionParts(version); valid {
		info.Version = version
	}
	return info
}

func installer(tag string) (name, url string) {
	name = "Syncworking-" + tag + "-windows-amd64.msi"
	return name, updateDownloads + tag + "/" + name
}

func InstallerURL(tag string) string {
	_, url := installer(tag)
	return url
}

func Check(current string) (Result, error) {
	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	return checkGitHubUpdate(client, current)
}

func checkGitHubUpdate(client *http.Client, current string) (Result, error) {
	request, err := http.NewRequest(http.MethodGet, updateAPI, nil)
	if err != nil {
		return Result{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	request.Header.Set("User-Agent", "Syncworking")
	response, err := client.Do(request)
	if err != nil {
		return Result{}, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return Result{Status: "noRelease"}, nil
	case http.StatusOK:
	default:
		return Result{}, fmt.Errorf("GitHub release lookup returned HTTP %d", response.StatusCode)
	}

	const maxReleaseBytes = 2 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReleaseBytes+1))
	if err != nil {
		return Result{}, err
	}
	if len(body) > maxReleaseBytes {
		return Result{}, errors.New("GitHub release response is too large")
	}
	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
		Assets     []struct {
			Name  string `json:"name"`
			URL   string `json:"browser_download_url"`
			State string `json:"state"`
			Size  int64  `json:"size"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &release); err != nil {
		return Result{}, err
	}
	latest, valid := releaseVersionParts(release.Tag)
	if !valid || release.Draft || release.Prerelease {
		return Result{}, errors.New("GitHub returned an invalid stable release")
	}
	if installed, known := releaseVersionParts(current); known && slices.Compare(latest, installed) <= 0 {
		return Result{Status: "upToDate", Version: release.Tag}, nil
	}
	name, url := installer(release.Tag)
	for _, asset := range release.Assets {
		if asset.Name == name && asset.URL == url && asset.State == "uploaded" && asset.Size > 0 {
			return Result{Status: "available", Version: release.Tag}, nil
		}
	}
	return Result{Status: "noInstaller", Version: release.Tag}, nil
}
