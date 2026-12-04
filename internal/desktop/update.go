package desktop

import (
	"errors"

	"github.com/dbwodlf3/Syncworking/internal/update"
)

func (d *Desktop) UpdateInfo() update.Info {
	return update.Current(d.releaseVersion)
}

func (d *Desktop) CheckUpdate() (update.Result, error) {
	info := d.UpdateInfo()
	if !info.Supported {
		return update.Result{}, errors.New("updates require Windows x64")
	}
	d.updateMu.Lock()
	defer d.updateMu.Unlock()
	d.updateTag = ""

	result, err := update.Check(info.Version)
	if err == nil && result.Status == "available" {
		d.updateTag = result.Version
	}
	return result, err
}

func (d *Desktop) OpenUpdateDownload(confirmedTag string) error {
	d.updateMu.Lock()
	if d.updateTag == "" || d.updateTag != confirmedTag || d.native == nil {
		d.updateMu.Unlock()
		return errors.New("check and confirm the update before downloading")
	}
	url := update.InstallerURL(d.updateTag)
	d.updateTag = ""
	d.updateMu.Unlock()
	return d.native.Browser.OpenURL(url)
}
