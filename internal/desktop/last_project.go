package desktop

import (
	"encoding/json"
	"errors"
	"log"
	"os"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

type lastProject struct {
	ID        string
	Binary    string `json:",omitempty"`
	JoinError string `json:",omitempty"` // Only kept for an update, which can follow at once.
}

func (d *Desktop) readLastProject() (lastProject, error) {
	var project lastProject
	if d.lastProjectPath == "" {
		return project, nil
	}
	data, err := os.ReadFile(d.lastProjectPath)
	if errors.Is(err, os.ErrNotExist) {
		return project, nil
	}
	if err != nil {
		return project, err
	}
	err = json.Unmarshal(data, &project)
	return project, err
}

func (d *Desktop) rememberLastProject(id, binary string) {
	if d.lastProjectPath == "" {
		return
	}
	d.resumeMu.Lock()
	defer d.resumeMu.Unlock()
	if err := atomicfile.WriteJSON(d.lastProjectPath, lastProject{ID: id, Binary: strings.TrimSpace(binary)}); err != nil {
		log.Printf("remember last project: %v", err)
	}
}

func (d *Desktop) forgetLastProject(id string) {
	d.resumeMu.Lock()
	defer d.resumeMu.Unlock()
	project, err := d.readLastProject()
	if err == nil && project.ID == id {
		err = os.Remove(d.lastProjectPath)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		log.Printf("forget last project: %v", err)
	}
}

func (d *Desktop) RestoreLoginProject() (DesktopState, error) {
	d.resumeMu.Lock()
	if !d.loginLaunch {
		d.resumeMu.Unlock()
		return DesktopState{}, nil
	}
	d.loginLaunch = false
	project, err := d.readLastProject()
	d.resumeMu.Unlock()
	if err != nil || project.ID == "" {
		return DesktopState{}, err
	}
	if _, err := d.registry().Read(project.ID); errors.Is(err, os.ErrNotExist) {
		return DesktopState{}, nil
	} else if err != nil {
		return DesktopState{}, err
	}
	return d.OpenProject(project.ID, project.Binary)
}
