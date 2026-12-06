//go:build !headless

package desktop

import (
	"os"

	"github.com/dbwodlf3/Syncworking/internal/update"
)

func (d *WindowService) UpdateInfo() update.Info { return d.updates.Info() }

func (d *WindowService) CheckUpdate() (string, error) { return d.updates.Prepare() }

func (d *WindowService) ApplyUpdate(version string) error {
	saved := false
	err := d.updates.Restart(version, func() error {
		if err := d.saveUpdateProjects(version); err != nil {
			return err
		}
		saved = true
		return nil
	})
	if err != nil && saved {
		_ = os.Remove(d.updateProjectsPath())
	}
	return err
}
