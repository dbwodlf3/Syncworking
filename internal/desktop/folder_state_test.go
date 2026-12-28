package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// scriptedEngine answers requests to the engine without a connection, so that
// a test can let time pass.
type scriptedEngine func(endpoint string, r *http.Request) any

func (e scriptedEngine) RoundTrip(r *http.Request) (*http.Response, error) {
	data, err := json.Marshal(e(strings.TrimPrefix(r.URL.Path, "/rest/"), r))
	if gone := r.Context().Err(); gone != nil {
		return nil, gone
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(data)), Request: r}, err
}

func (e scriptedEngine) session() *syncSession {
	return &syncSession{url: "https://engine", key: "key", client: &http.Client{Transport: e}, done: make(chan struct{})}
}

func TestAwaitFolder(t *testing.T) {
	type file struct {
		Name, ModifiedBy string
		Version          []string
		Deleted          bool
	}
	type failure struct{ Path, Error string }
	const device, sequence = "ABCDEFG-1234567", 7
	needs := func(name string, version any) file {
		return file{Name: name, ModifiedBy: "ABCDEFG", Version: []string{fmt.Sprint(version)}}
	}
	inUse := []failure{{"a", "syncing: in use"}}
	foreign := file{Name: "b", ModifiedBy: "HIJKLMN", Version: []string{"1"}}
	until := func(end time.Duration, files ...file) func(time.Duration) []file {
		return func(d time.Duration) []file {
			if d > end {
				return nil
			}
			return files
		}
	}
	for _, tc := range []struct {
		name string
		// What the engine needs some time after the sequence has arrived.
		need    func(time.Duration) []file
		failed  []failure
		other   bool          // The engine transfers something else all the time.
		early   bool          // The first answer with the sequence does not count the need yet.
		lacked  []file        // What the peer does not have either.
		crowd   time.Duration // Since then a third device has more files than the engine lists.
		results bool          // The peer has run a command.
		before  map[string]neededFile
		want    folderLack
		err     error
		after   time.Duration
	}{
		{name: "everything there", need: until(-1), after: 0},
		{name: "needed only at the second look", need: until(4*time.Second, needs("a", 1)), early: true, after: 4 * time.Second},
		{name: "on the way", need: func(d time.Duration) []file {
			if d > 40*time.Second {
				return nil
			}
			return []file{needs("a", 1)}
		}, other: true, after: 40 * time.Second},
		{name: "saved once more", need: func(d time.Duration) []file {
			if d > 20*time.Second {
				return nil
			}
			return []file{needs("a", d > 10*time.Second)}
		}, other: true, after: 20 * time.Second},
		{name: "changed after the command was sent", need: func(d time.Duration) []file {
			if d > time.Second {
				return []file{needs("later", 1)}
			}
			return []file{needs("a", 1)}
		}, after: time.Second},
		{name: "a file that a program writes all the time", need: func(d time.Duration) []file {
			return []file{needs("state.json", d/(150*time.Millisecond))}
		}, other: true, want: folderLack{restless: []string{"state.json"}}, after: restlessTime},
		{name: "in use", need: func(time.Duration) []file { return []file{needs("a", 1)} }, failed: inUse, other: true,
			want: folderLack{blocked: map[string]string{"a": "syncing: in use"}}, err: errFilesStalled, after: 30 * time.Second},
		{name: "a directory that stays", need: func(time.Duration) []file {
			kept := needs("a", 1)
			kept.Deleted = true
			return []file{kept}
		}, failed: inUse, want: folderLack{kept: []string{"a"}}},
		{name: "a file of a third device that the peer has", need: until(5*time.Second, foreign), lacked: []file{needs("c", 1)}, after: 5 * time.Second},
		{name: "a file of a third device that has left", need: until(time.Hour, foreign), lacked: []file{foreign}},
		{name: "a result", results: true, need: until(5*time.Second, needs("a", 2)), before: map[string]neededFile{"a": {version: "1"}}, after: 5 * time.Second},
		{name: "no result, because it was missing before", results: true, need: until(time.Hour, needs("a", 1)), before: map[string]neededFile{"a": {version: "1"}}},
		{name: "no result, because a third device has made it", results: true, need: until(time.Hour, foreign)},
		{name: "a result behind the end of the list", results: true, need: until(10*time.Second, needs("z", 1)), crowd: time.Second, after: 10 * time.Second},
		{name: "a list that hides whether there are more", results: true, need: until(5*time.Second, needs("a", 1)), crowd: -1,
			want: folderLack{coming: []string{"a"}}, err: errFilesStalled, after: 35 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				start := time.Now()
				const arrival = 3 * time.Second
				var looks atomic.Int32
				session := scriptedEngine(func(endpoint string, r *http.Request) any {
					var need []file
					passed := time.Since(start) - arrival
					if passed >= 0 {
						need = tc.need(passed)
					}
					items := len(need)
					if tc.crowd != 0 && passed >= tc.crowd {
						items++ // The number is from before the others.
					}
					switch endpoint {
					case "db/need":
						if items > len(need) {
							for i := range 1500 {
								need = append(need, file{Name: fmt.Sprintf("m%04d", i), ModifiedBy: "HIJKLMN", Version: []string{"1"}})
							}
							slices.SortFunc(need, func(a, b file) int { return strings.Compare(a.Name, b.Name) })
							most, _ := strconv.Atoi(r.URL.Query().Get("perpage"))
							need = need[:most]
						}
						return map[string]any{"rest": need}
					case "db/file":
						latest, here := map[string]any{"version": []string{"1"}}, map[string]any{}
						if len(need) == 0 {
							here = latest
						}
						return map[string]any{"global": latest, "local": here}
					case "folder/errors":
						return map[string]any{"errors": tc.failed}
					case "db/completion":
						return map[string]int{"needItems": len(tc.lacked)}
					case "db/remoteneed":
						if r.URL.Query().Get("device") != device {
							t.Error("asks for the files of ", r.URL.Query())
						}
						return map[string]any{"files": tc.lacked}
					}
					state := folderState{State: "idle", NeedTotalItems: items, RemoteSequence: map[string]int64{device: sequence - 1}}
					if time.Since(start) >= arrival {
						state.RemoteSequence[device] = sequence
						if tc.early && looks.Add(1) == 1 {
							state.NeedTotalItems = 0
						}
					}
					if tc.other {
						state.State = "syncing"
					}
					return state
				}).session()
				wait := folderWait{folder: projects.Folder{ID: "folder"}, device: device, sequence: sequence, results: tc.results, before: tc.before}
				lack, err := session.awaitFolder(t.Context(), wait, 30*time.Second, func(folderLack) {})
				close(session.done)
				if !errors.Is(err, tc.err) || fmt.Sprint(lack) != fmt.Sprint(tc.want) {
					t.Errorf("%+v, %v; want %+v, %v", lack, err, tc.want, tc.err)
				}
				if passed := time.Since(start) - arrival; passed < tc.after || passed > tc.after+3*time.Second {
					t.Errorf("returned %v after the arrival, want %v", passed, tc.after)
				}
			})
		})
	}
}

func TestAwaitFolderThatDoesNotWork(t *testing.T) {
	wait := func(t *testing.T, session *syncSession) error {
		_, err := session.awaitFolder(t.Context(), folderWait{device: "device", sequence: 1}, time.Minute, func(folderLack) {})
		return err
	}
	state := folderState{State: "error", Error: "folder marker missing"}
	if err := wait(t, scriptedEngine(func(string, *http.Request) any { return state }).session()); err == nil || err.Error() != state.Error {
		t.Error(err)
	}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		restarting := scriptedEngine(func(string, *http.Request) any {
			if time.Since(start) < time.Second {
				return folderState{}
			}
			return folderState{State: "idle", RemoteSequence: map[string]int64{"device": 1}}
		}).session()
		if err := wait(t, restarting); err != nil {
			t.Error(err)
		}
		if err := wait(t, scriptedEngine(func(string, *http.Request) any { return folderState{} }).session()); !errors.Is(err, errFolderPaused) {
			t.Error(err)
		}
		silent := &syncSession{done: make(chan struct{})}
		if err := wait(t, silent); !errors.Is(err, errFilesStalled) {
			t.Error(err)
		}
		close(silent.done)
		if err := wait(t, silent); !errors.Is(err, errProjectClosed) {
			t.Error(err)
		}
	})
}

// Agents read these reasons, also on another PC.
func TestEngineProblems(t *testing.T) {
	for _, tc := range []struct{ reason, want string }{
		{`syncing: finishing: removing item to be replaced: remove \\?\C:\Users\Public\Jane Doe\Film\first.txt: The process cannot access the file because it is being used by another process.`,
			"finishing: removing item to be replaced: remove …: The process cannot access the file because it is being used by another process."},
		{`syncing: finishing: replacing: rename \\?\D:\Film\~syncthing~a.txt.tmp \\?\D:\Film\a.txt: Access is denied.`, "finishing: replacing: rename …: Access is denied."},
		{`open \\?\UNC\server\share\Film\한글.txt: 액세스가 거부되었습니다.`, "open …: 액세스가 거부되었습니다."},
		{`lstat \\SERVER_NAME\share\Film: The network path was not found.`, "lstat …: The network path was not found."},
		{"folder marker missing (this indicates potential data loss)", "folder marker missing (this indicates potential data loss)"},
		{strings.Repeat("가", 300) + "the cause", "…" + strings.Repeat("가", 191) + "the cause"},
	} {
		if got := shortReason(tc.reason); got != tc.want {
			t.Errorf("%q, want %q", got, tc.want)
		}
	}
	gone := scriptedEngine(func(string, *http.Request) any { return func() {} }).session()
	if err := gone.wait(t.Context(), http.MethodGet, "db/status", nil); err == nil || strings.Contains(err.Error(), "https://") {
		t.Errorf("names the address of the engine: %v", err)
	}
}

// An archive or a copy can bring rules that are older than the project.
func TestChangedRules(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	write := func(name, text string, written time.Time) {
		t.Helper()
		file := filepath.Join(folder.Path, name)
		if err := errors.Join(os.WriteFile(file, []byte(text), 0600), os.Chtimes(file, written, written)); err != nil {
			t.Fatal(err)
		}
	}
	old := time.Now().AddDate(-1, 0, 0)
	touch := func(*syncSession) { write(".stignore", "/data\n#include more", time.Now().Add(time.Minute)) }
	for _, tc := range []struct {
		name   string
		early  bool // The engine has not read the folder before.
		change func(*syncSession)
		want   bool
	}{
		{"nothing", false, func(*syncSession) {}, false},
		{"other rules", false, func(*syncSession) { write(".stignore", "/other\n#include more", old) }, true},
		{"other rules in a new folder", true, func(*syncSession) { write(".stignore", "/other\n#include more", old) }, true},
		{"an included rule", false, func(*syncSession) { write("more", "/one\n/two", old) }, true},
		{"no rules", false, func(*syncSession) { _ = os.Remove(filepath.Join(folder.Path, ".stignore")) }, true},
		{"while the engine started", false, touch, true},
		{"the first rules of a new folder", true, touch, false},
		{"applied already", false, func(session *syncSession) {
			touch(session)
			session.published.Store(folder.ID, &publishedFolder{path: folder.Path, rules: shareRules(folder.Path), left: map[string]uint64{}})
		}, false},
		{"another directory", false, func(session *syncSession) {
			session.published.Store(folder.ID, &publishedFolder{path: t.TempDir(), rules: []string{"/other"}, left: map[string]uint64{}})
		}, false},
	} {
		write(".stignore", "/data\n#include more", old)
		write("more", "/one", old)
		session := &syncSession{started: time.Now()}
		session.noteFolder(folder, tc.early)
		tc.change(session)
		session.noteFolder(folder, tc.early)
		if rules, changed := session.rulesChanged(folder); changed != tc.want {
			t.Errorf("%s: %q, changed: %v", tc.name, rules, changed)
		}
	}
}

// Syncworking writes the rules of a folder that this PC gets later. The engine
// has never read it with others. The time of the file tells that only about a
// folder that the engine has had since its start.
func TestRulesOfANewFolder(t *testing.T) {
	d, fake := testDesktop(t), startFakeEngine(t)
	entry := saveTestProject(t, d, t.TempDir())
	engine := openFakeSession(t, d, fake, entry).engine
	engine.active.started = time.Now().Add(-time.Hour)
	id := entry.Project.Folders[0].ID
	for _, tc := range []struct {
		name   string
		change func()
		want   bool
	}{
		{"new", func() {}, false},
		{"there since the start", engine.active.published.Clear, true},
		{"paused until now", func() {
			engine.active.published.Clear()
			fake.folders[id]["paused"] = true
		}, false},
		{"in another place until now", func() { fake.folders[id]["path"] = t.TempDir() }, false},
	} {
		tc.change()
		if err := engine.configure(entry.Project); err != nil {
			t.Fatal(tc.name, err)
		}
		if _, changed := engine.active.rulesChanged(engine.active.project.Folders[0]); changed != tc.want {
			t.Errorf("%s: the engine may have read the folder with other rules: %v", tc.name, changed)
		}
	}
}

func TestIgnoredNames(t *testing.T) {
	rules := []string{"// Dependencies", "node_modules", "(?i)(?d).DS_Store", "/build", "/packages/*/out", "/docs/generated", "*.log", "cache?", "outputs{,~*}", "[ab].txt", "nested/names", "", "(?i)!keep.tmp", "*.tmp"}
	skip := projects.ScanExclusions(rules)
	for name, want := range map[string]bool{
		"node_modules": true, "src/node_modules": true, ".DS_Store": true, "build": true, "src/build": false, "docs/generated": true, "generated": false,
		"src/error.log": true, "cache1": true, "caches1": false, "outputs": true, ".stfolder": true, ".stignore": true, "src/.stignore": false,
		"packages/a/out": true, "packages/a/src/out": false, "other/packages/a/out": false,
		// The engine has to decide about these.
		"a.txt": false, "nested/names": false, "keep.tmp": false, "other.tmp": false,
	} {
		if skip(filepath.FromSlash(name)) != want {
			t.Errorf("%s: %v", name, !want)
		}
	}
}

// After the start of the engine, its first transfer can take hours. It answers no
// request to scan before the end.
func TestAwaitRulesDuringATransfer(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		var requests atomic.Int32
		session := scriptedEngine(func(endpoint string, r *http.Request) any {
			requests.Add(1)
			switch passed := time.Since(start); {
			case endpoint == "db/scan":
				<-r.Context().Done()
			case endpoint != "db/status":
				t.Error("asks the engine for ", endpoint)
			case passed < time.Second:
				return folderState{State: "sync-waiting"}
			case passed < 10*time.Second:
				return folderState{State: "scanning"}
			}
			return folderState{State: "syncing"}
		}).session()
		if err := session.awaitRules(t.Context(), folder); err != nil {
			t.Error(err)
		}
		if took := time.Since(start); took < 10*time.Second || took > 11*time.Second {
			t.Errorf("continues after %v, although the engine reads the folder for ten seconds", took)
		}
		before := requests.Load()
		if err := session.awaitRules(t.Context(), folder); err != nil || requests.Load() != before {
			t.Errorf("asks the engine again before the next command: %v", err)
		}
	})
}

// The engine starts one folder after the other again. On a busy PC that can take
// longer than the app waits for its answer.
func TestPublishDuringASlowChange(t *testing.T) {
	folder := projects.Folder{ID: "folder", Path: t.TempDir()}
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		const applied = 2 * applyLimit
		session := scriptedEngine(func(endpoint string, r *http.Request) any {
			switch endpoint {
			case "config":
				select {
				case <-time.After(applied):
				case <-r.Context().Done(): // The engine goes on, but nobody hears of its end.
				}
			case "db/scan":
				if passed := time.Since(start); passed < applied {
					t.Errorf("relies on a scan after %v, which the change can still end", passed)
				}
			case "db/browse":
				return []string{}
			}
			return folderState{State: "idle"}
		}).session()
		if err := session.api(http.MethodPut, "config", nil, nil); !engineBusy(err) || time.Since(start) != applyLimit {
			t.Errorf("%v after %v", err, time.Since(start))
		}
		impatient, done := context.WithTimeout(t.Context(), time.Second)
		defer done()
		if _, _, err := session.publishFolder(impatient, folder); !errors.Is(err, context.DeadlineExceeded) || time.Since(start) != applyLimit+time.Second {
			t.Errorf("gives up after %v: %v", time.Since(start), err)
		}
		if _, _, err := session.publishFolder(t.Context(), folder); err != nil {
			t.Error(err)
		}
		if passed := time.Since(start); passed != applied {
			t.Errorf("published after %v, want %v", passed, applied)
		}
		asked := time.Now()
		if err := session.api(http.MethodGet, "config", nil, nil); !engineBusy(err) || time.Since(asked) != pollLimit {
			t.Errorf("a read ends after %v: %v", time.Since(asked), err)
		}
	})
}

func TestChangesThatStartFolders(t *testing.T) {
	for request, want := range map[string]bool{
		"PUT config": true, "PUT config/folders": true, "PATCH config/folders/ID": true, "DELETE config/folders/ID": true, "DELETE config/devices/ID": true,
		"GET config": false, "PATCH config/devices/ID": false, "PATCH config/options": false, "POST system/resume?device=ID": false, "POST db/scan?folder=ID": false,
	} {
		if method, endpoint, _ := strings.Cut(request, " "); startsFolders(method, endpoint) != want {
			t.Errorf("%s: %v", request, !want)
		}
	}
}

// The paths are a part of the address, which the engine limits.
func TestScanManyPaths(t *testing.T) {
	var got []string
	requests := 0
	session := scriptedEngine(func(_ string, r *http.Request) any {
		if requests++; len(r.URL.RawQuery) > 500<<10 {
			t.Errorf("an address of %d bytes", len(r.URL.RawQuery))
		}
		got = append(got, r.URL.Query()["sub"]...)
		return nil
	}).session()
	var paths []string
	for i := range 900 {
		paths = append(paths, fmt.Sprint(strings.Repeat("긴 이름의 폴더/", 10), i))
	}
	paths = append(paths, strings.Repeat("긴", 32000))
	if err := session.scan(t.Context(), "folder", paths); err != nil || !slices.Equal(got, paths) || requests < 2 {
		t.Errorf("%d of %d paths in %d requests, %v", len(got), len(paths), requests, err)
	}
	requests = 0
	if err := session.scan(t.Context(), "folder", nil); err != nil || requests != 0 {
		t.Errorf("%d requests without a path, %v", requests, err)
	}
}
