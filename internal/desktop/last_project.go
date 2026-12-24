package desktop

import (
	"errors"
	"log"
	"os"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
)

type lastProject struct {
	ID        string
	Binary    string `json:",omitempty"`
	JoinError string `json:",omitempty"` // Only kept for an update, which can follow at once.
}

// lastProjects are those that sync, or that did when the app ended. The one
// opened last comes first, because earlier versions know no others.
type lastProjects struct {
	lastProject
	Others []lastProject `json:",omitempty"` // In the order in which they were opened.
}

func withID(id string) func(lastProject) bool {
	return func(project lastProject) bool { return project.ID == id }
}

// readLastProjects returns them in the order in which they were opened.
func (d *Desktop) readLastProjects() ([]lastProject, error) {
	last, err := readNote[lastProjects](d.lastProjectPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || last.ID == "" {
		return nil, err
	}
	return append(last.Others, last.lastProject), nil
}

func (d *Desktop) rememberLastProject(id, binary string) {
	d.changeLastProjects(id, lastProject{ID: id, Binary: strings.TrimSpace(binary)})
}

// forgetLastProject is for a project that somebody stops. The app does not start
// it by itself any more.
func (d *Desktop) forgetLastProject(id string) { d.changeLastProjects(id) }

func (d *Desktop) changeLastProjects(id string, opened ...lastProject) {
	if d.lastProjectPath == "" {
		return
	}
	d.resumeMu.Lock()
	defer d.resumeMu.Unlock()
	if d.stopped == nil {
		d.stopped = make(map[string]bool)
	}
	d.stopped[id] = len(opened) == 0
	projects, err := d.readLastProjects()
	if err == nil {
		err = d.saveLastProjects(append(slices.DeleteFunc(projects, withID(id)), opened...))
	}
	if err != nil {
		log.Printf("remember the projects that sync: %v", err)
	}
}

func (d *Desktop) saveLastProjects(projects []lastProject) error {
	last := len(projects) - 1
	if last < 0 {
		if err := os.Remove(d.lastProjectPath); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return atomicfile.WriteJSON(d.lastProjectPath, lastProjects{projects[last], projects[:last]})
}

func (d *Desktop) wasStopped(id string) bool {
	d.resumeMu.Lock()
	defer d.resumeMu.Unlock()
	return d.stopped[id]
}
