package main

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

// The Windows release workflow sets this to its release tag at link time.
var releaseVersion string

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

type UpdateInfo struct {
	Supported bool
	Version   string
}

type UpdateCheck struct {
	Status  string
	Version string
}

func (d *Desktop) UpdateInfo() UpdateInfo {
	info := UpdateInfo{Supported: runtime.GOOS == "windows" && runtime.GOARCH == "amd64"}
	if _, valid := releaseVersionParts(releaseVersion); valid {
		info.Version = releaseVersion
	}
	return info
}

func updateInstaller(tag string) (name, url string) {
	name = "Syncworking-" + tag + "-windows-amd64.msi"
	return name, updateDownloads + tag + "/" + name
}

func (d *Desktop) CheckUpdate() (UpdateCheck, error) {
	info := d.UpdateInfo()
	if !info.Supported {
		return UpdateCheck{}, errors.New("updates require Windows x64")
	}
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	d.updateTag = ""

	client := &http.Client{
		Timeout: 12 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	result, err := checkGitHubUpdate(client, info.Version)
	if err == nil && result.Status == "available" {
		d.updateTag = result.Version
	}
	return result, err
}

func checkGitHubUpdate(client *http.Client, current string) (UpdateCheck, error) {
	request, err := http.NewRequest(http.MethodGet, updateAPI, nil)
	if err != nil {
		return UpdateCheck{}, err
	}
	request.Header.Set("Accept", "application/vnd.github+json")
	request.Header.Set("X-GitHub-Api-Version", "2026-03-10")
	request.Header.Set("User-Agent", "Syncworking")
	response, err := client.Do(request)
	if err != nil {
		return UpdateCheck{}, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusNotFound:
		return UpdateCheck{Status: "noRelease"}, nil
	case http.StatusOK:
	default:
		return UpdateCheck{}, fmt.Errorf("GitHub release lookup returned HTTP %d", response.StatusCode)
	}

	const maxReleaseBytes = 2 << 20
	body, err := io.ReadAll(io.LimitReader(response.Body, maxReleaseBytes+1))
	if err != nil {
		return UpdateCheck{}, err
	}
	if len(body) > maxReleaseBytes {
		return UpdateCheck{}, errors.New("GitHub release response is too large")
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
		return UpdateCheck{}, err
	}
	latest, valid := releaseVersionParts(release.Tag)
	if !valid || release.Draft || release.Prerelease {
		return UpdateCheck{}, errors.New("GitHub returned an invalid stable release")
	}
	if installed, known := releaseVersionParts(current); known && slices.Compare(latest, installed) <= 0 {
		return UpdateCheck{Status: "upToDate", Version: release.Tag}, nil
	}
	name, url := updateInstaller(release.Tag)
	for _, asset := range release.Assets {
		if asset.Name == name && asset.URL == url && asset.State == "uploaded" && asset.Size > 0 {
			return UpdateCheck{Status: "available", Version: release.Tag}, nil
		}
	}
	return UpdateCheck{Status: "noInstaller", Version: release.Tag}, nil
}

func (d *Desktop) OpenUpdateDownload(confirmedTag string) error {
	d.updateMu.Lock()
	if d.updateTag == "" || d.updateTag != confirmedTag || d.native == nil {
		d.updateMu.Unlock()
		return errors.New("check and confirm the update before downloading")
	}
	_, url := updateInstaller(d.updateTag)
	d.updateTag = ""
	d.updateMu.Unlock()
	return d.native.Browser.OpenURL(url)
}
