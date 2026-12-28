package desktop

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

func TestFilesArriveOnceTheyAreFree(t *testing.T) {
	pc := syncedPC{directory: t.TempDir()}
	pc.write(t, "scenes/open.txt", "old")
	pc.write(t, "locked.txt", "old")
	pc.write(t, "other.txt", "old")
	folder := projects.Folder{ID: "folder", Path: pc.directory}
	synctest.Test(t, func(t *testing.T) {
		start, state, pause := time.Now(), "idle", 0
		var restarts []time.Duration
		missing := map[string]bool{"scenes/open.txt": true, "locked.txt": true, "other.txt": true}
		others := 0 // Missing files that the engine lists before these. Its number is from before them.
		// The watcher and the test both use the fake engine. Advancing the
		// clock alone does not synchronize their access to its state.
		var mu sync.Mutex
		change := func(edit func()) {
			mu.Lock()
			defer mu.Unlock()
			edit()
		}
		history := func() []time.Duration {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(restarts)
		}
		reset := func() { change(func() { restarts = nil }) }
		session := scriptedEngine(func(endpoint string, r *http.Request) any {
			if endpoint == "db/scan" {
				time.Sleep(time.Minute)
				return nil
			}
			mu.Lock()
			defer mu.Unlock()
			switch {
			case endpoint == "db/status":
				return folderState{State: state, NeedTotalItems: len(missing)}
			case endpoint == "db/need":
				var files []map[string]any
				for i := range others {
					files = append(files, map[string]any{"name": fmt.Sprint("a", i), "version": []string{"1"}})
				}
				for name := range missing {
					files = append(files, map[string]any{"name": name, "version": []string{"1"}})
				}
				most, _ := strconv.Atoi(r.URL.Query().Get("perpage"))
				return map[string]any{"rest": files[:min(most, len(files))]}
			case endpoint == "db/browse", endpoint == "db/file", endpoint == "folder/errors":
				return nil
			case endpoint != "config/folders/folder":
				t.Error("asks the engine for ", endpoint)
			case r.Method == http.MethodPatch:
				var change struct{ PullerPauseS int }
				if err := json.NewDecoder(r.Body).Decode(&change); err != nil || change.PullerPauseS == pause {
					t.Error("changes nothing, so the engine does not start the folder again: ", err)
				}
				pause = change.PullerPauseS
				restarts = append(restarts, time.Since(start).Truncate(time.Second))
			}
			return map[string]int{"pullerPauseS": pause}
		}).session()
		defer close(session.done)
		expect := func(what string, want int) {
			t.Helper()
			if got := history(); len(got) != want {
				t.Errorf("%s: the folder has started again at %v, want %d times", what, got, want)
			}
		}
		tried := make(map[string]bool)
		blocked := func(names ...string) {
			reasons := make(map[string]string)
			for _, name := range names {
				reasons[name] = "syncing: in use"
			}
			session.fetchOnceFree(folder, reasons, tried)
		}
		release := pc.hold(t, "scenes/open.txt")
		blocked("scenes/open.txt")
		time.Sleep(20 * time.Minute)
		expect("while a program has the file open", 0)
		release()
		time.Sleep(11 * time.Second)
		expect("afterwards", 1)

		// An attempt does not help with every problem.
		reset()
		for range 300 {
			blocked("scenes/open.txt", "locked.txt")
			time.Sleep(time.Second)
		}
		expect("five minutes with another problem", 1)
		// The person can have solved it before the next command.
		tried = make(map[string]bool)
		reset()
		blocked("locked.txt")
		time.Sleep(10 * time.Second)
		expect("for the next command", 1)

		// The next version finds the file open again.
		time.Sleep(2 * time.Minute)
		reset()
		for range 30 {
			release = pc.hold(t, "scenes/open.txt")
			blocked("scenes/open.txt", "locked.txt")
			time.Sleep(5 * time.Second)
			release()
			time.Sleep(5 * time.Second)
		}
		times := history()
		if len(times) < 3 {
			t.Error("does not look after a file that a program has opened again: ", times)
		}
		for i := 1; i < len(times); i++ {
			if pause := times[i] - times[i-1]; pause < time.Minute {
				t.Error("tries again after ", pause)
			}
		}

		time.Sleep(2 * time.Minute)
		change(func() { restarts, state = nil, "syncing" })
		blocked("other.txt")
		time.Sleep(10 * time.Second)
		expect("while the engine transfers other files", 0)
		change(func() { state = "idle" })
		go session.publishFolder(t.Context(), folder)
		time.Sleep(50 * time.Second)
		expect("while the engine reads what has been saved", 0)
		time.Sleep(5 * time.Minute)
		expect("after that", 1)

		tried = make(map[string]bool)
		reset()
		session.project.Folders = []projects.Folder{folder}
		go (&syncEngine{active: session}).scanFolders()
		synctest.Wait()
		blocked("other.txt")
		time.Sleep(50 * time.Second)
		expect("while the engine looks for deletions", 0)
		time.Sleep(time.Minute)
		expect("after them", 1)

		// Nobody waits for the files any more. The program can start again before
		// the engine gets to its file, or with the new version.
		for _, arrives := range []bool{false, true} {
			time.Sleep(5 * time.Minute)
			tried = make(map[string]bool)
			change(func() { restarts, missing["scenes/open.txt"] = nil, true })
			release = pc.hold(t, "scenes/open.txt")
			blocked("scenes/open.txt")
			time.Sleep(time.Minute)
			release()
			time.Sleep(11 * time.Second)
			expect("once the program has ended", 1)
			if arrives {
				change(func() { delete(missing, "scenes/open.txt") })
			}
			release = pc.hold(t, "scenes/open.txt")
			time.Sleep(10 * time.Minute)
			release()
			time.Sleep(5 * time.Minute)
			if arrives {
				expect("after the program has had the new version", 1)
			} else {
				expect("after the program has started and ended again", 2)
			}
		}

		time.Sleep(5 * time.Minute)
		tried = make(map[string]bool)
		change(func() { restarts, others = nil, 2000 })
		release = pc.hold(t, "locked.txt")
		blocked("locked.txt")
		time.Sleep(time.Minute)
		release()
		time.Sleep(11 * time.Second)
		expect("with more missing files than the engine lists", 1)
		change(func() { others = 0 })
		time.Sleep(5 * time.Minute)

		// The person has moved the folder. The program has the file open in the new
		// place, and the old one is still there.
		moved := syncedPC{directory: t.TempDir()}
		moved.write(t, "locked.txt", "old")
		release = pc.hold(t, "locked.txt")
		tried = make(map[string]bool)
		reset()
		blocked("locked.txt")
		folder.Path = moved.directory
		session.noteFolder(folder, true)
		time.Sleep(time.Minute)
		tried = make(map[string]bool)
		releaseMoved := moved.hold(t, "locked.txt")
		blocked("locked.txt")
		release()
		time.Sleep(5 * time.Minute)
		expect("while the file is open in the new place", 0)
		releaseMoved()
		time.Sleep(11 * time.Second)
		expect("afterwards", 1)

		// The engine must not read another directory in this place.
		time.Sleep(5 * time.Minute)
		profile := t.TempDir()
		session.manifestDir = filepath.Join(profile, "manifest")
		identities, err := readFolderIdentities(profile)
		if err != nil {
			t.Fatal(err)
		}
		identities.remember(sharedFolders{folders: []projects.Folder{folder}})
		releaseMoved = moved.hold(t, "locked.txt")
		tried = make(map[string]bool)
		reset()
		blocked("locked.txt")
		time.Sleep(time.Minute)
		synctest.Wait() // The look of this moment still finds the file open.
		releaseMoved()
		if err := errors.Join(os.Rename(folder.Path, folder.Path+" before"), os.Mkdir(folder.Path, 0700)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(time.Minute)
		expect("with another folder in this place", 0)
	})
}
