package desktop

import (
	"context"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// blockedFiles are files of a folder that the engine could not write, mostly
// because a program here has them open.
type blockedFiles struct {
	mu      sync.Mutex
	names   map[string]bool // With slashes. True after another attempt of the engine.
	watched bool
}

// fetchOnceFree has the engine fetch files as soon as no program has them open
// any more. By itself it tries again after a minute, then after two, and at last
// every hour, and it reads the whole new version each time.
//
// Another attempt does not help with every problem. Those in tried have had one
// for the caller and get the next only if a program has them open again.
func (session *syncSession) fetchOnceFree(folder projects.Folder, blocked map[string]string, tried map[string]bool) {
	kept, _ := session.blocked.LoadOrStore(folder.ID, &blockedFiles{names: make(map[string]bool)})
	files := kept.(*blockedFiles)
	files.mu.Lock()
	defer files.mu.Unlock()
	for name := range blocked {
		if tried[name] && !fileInUse(filepath.Join(folder.Path, filepath.FromSlash(name))) {
			continue
		}
		tried[name], files.names[name] = true, false
		if !files.watched {
			files.watched = true
			go session.watchBlocked(folder, files)
		}
	}
}

func (session *syncSession) watchBlocked(folder projects.Folder, files *blockedFiles) {
	const atMostEvery = time.Minute // The engine reads the whole folder as well.
	var fetched time.Time
	for start := time.Now(); ; {
		select {
		case <-session.done:
			return
		// A document can stay open for days.
		case <-time.After(min(max(time.Second, time.Since(start)/60), 10*time.Second)):
		}
		if kept, _ := session.blocked.Load(folder.ID); kept != files {
			return // The folder is gone or in another place.
		}
		if time.Since(fetched) < atMostEvery {
			continue
		}
		found, over := files.look(folder.Path)
		if over {
			return
		}
		if len(found) > 0 && !session.replaced(folder) && session.fetchFreed(folder.ID, files, found) {
			fetched = time.Now()
		}
	}
}

// look returns the files that no program has open any more, and with true those
// that one has open again after another attempt. When there are none to wait
// for, the watch is over.
func (files *blockedFiles) look(folder string) (found map[string]bool, over bool) {
	files.mu.Lock()
	defer files.mu.Unlock()
	found = make(map[string]bool)
	for name, tried := range files.names {
		if inUse := fileInUse(filepath.Join(folder, filepath.FromSlash(name))); tried || !inUse {
			found[name] = inUse
		}
	}
	files.watched = len(files.names) > 0
	return found, !files.watched
}

// fetchFreed has the engine fetch those of the found files that it still needs,
// and tells whether it does.
func (session *syncSession) fetchFreed(folder string, files *blockedFiles, found map[string]bool) bool {
	ctx, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	state, err := session.folderState(ctx, folder)
	if err != nil || state.State != "idle" {
		return false
	}
	needed, complete, err := session.needed(ctx, folder, "", state.NeedTotalItems)
	if err != nil {
		return false
	}
	files.mu.Lock()
	var free []string
	for name, inUse := range found {
		_, missing := needed[filepath.FromSlash(name)]
		switch {
		case !missing && complete || !inUse && files.names[name]:
			delete(files.names, name) // It is here, or has another problem.
		case inUse:
			files.names[name] = false // The program was faster than the engine.
		default:
			free = append(free, name)
		}
	}
	files.mu.Unlock()
	if len(free) == 0 || !session.fetchAgain(folder) {
		return false
	}
	files.mu.Lock()
	defer files.mu.Unlock()
	for _, name := range free {
		files.names[name] = true
	}
	return true
}

// fetchAgain has the engine start an idle folder again. Only that makes it fetch
// everything now without an effect on the connections. It does so for a changed
// setting, and 0 and 60 seconds are the same one here.
func (session *syncSession) fetchAgain(folder string) bool {
	var settings struct{ PullerPauseS int }
	if err := session.load("config/folders/"+folder, &settings); err != nil {
		return false
	}
	if !session.scanning.TryLock() {
		return false
	}
	defer session.scanning.Unlock()
	ctx, done := context.WithTimeout(context.Background(), time.Minute)
	defer done()
	if state, err := session.folderState(ctx, folder); err != nil || state.State != "idle" {
		return false
	}
	pause := 60
	if settings.PullerPauseS == pause {
		pause = 0
	}
	err := session.api(http.MethodPatch, "config/folders/"+folder, map[string]int{"pullerPauseS": pause}, nil)
	return err == nil || engineBusy(err) // It goes on with the change.
}
