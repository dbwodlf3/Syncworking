package desktop

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// A file that changes again and again is not worth more of a delay.
const restlessTime = 5 * time.Second

var (
	errProjectClosed = errors.New("the project was closed")
	errFolderPaused  = errors.New("the folder is paused, because Syncworking cannot use its directory")
	errFilesStalled  = errors.New("the files do not arrive")
	errEngineBusy    = errors.New("the sync engine is still busy with other files")
)

type folderState struct {
	State          string           // "idle", "error" or what the engine does now. Empty while the folder is paused.
	Error          string           // Why the engine cannot use the folder.
	Sequence       int64            // Of this PC's last change.
	RemoteSequence map[string]int64 // Of the last change that a peer has told this PC.
	NeedTotalItems int
	NeedBytes      int64
}

func (session *syncSession) folderState(ctx context.Context, folder string) (state folderState, err error) {
	for range 10 {
		state = folderState{}
		if err = session.wait(ctx, http.MethodGet, "db/status?"+url.Values{"folder": {folder}}.Encode(), &state); err != nil || state.State != "" {
			break
		}
		// A change to its settings also stops a folder, but only for a moment.
		select {
		case <-session.done:
			return state, errProjectClosed
		case <-ctx.Done():
			return state, context.Cause(ctx)
		case <-time.After(300 * time.Millisecond):
		}
	}
	switch {
	case err != nil:
	case state.State == "":
		err = errFolderPaused
	case state.State == "error":
		err = errors.New(cmp.Or(shortReason(state.Error), "the engine cannot use the folder"))
	}
	return state, err
}

// wait is api without its short time limit. The engine answers some requests
// only after it has read the folder or finished a transfer.
func (session *syncSession) wait(ctx context.Context, method, endpoint string, output any) error {
	if session.client == nil {
		return errors.New("the engine does not run")
	}
	request, err := http.NewRequestWithContext(ctx, method, session.url+"/rest/"+endpoint, nil)
	if err != nil {
		return err
	}
	if session.key != "" && request.URL.Scheme != "https" {
		return errors.New("the engine needs a protected connection")
	}
	request.Header.Set("X-API-Key", session.key)
	client := *session.client
	client.Timeout = 0
	response, err := client.Do(request)
	if err != nil {
		return engineFailure(ctx, err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		reason, _ := io.ReadAll(io.LimitReader(response.Body, 300))
		return fmt.Errorf("the engine answered with HTTP %d (%s)", response.StatusCode, shortReason(strings.TrimSpace(string(reason))))
	}
	if output == nil {
		return nil
	}
	if err := json.NewDecoder(response.Body).Decode(output); err != nil {
		return engineFailure(ctx, err)
	}
	return nil
}

// engineFailure tells why ctx has ended, or what has failed. The internal
// address of the engine would only confuse an agent.
func engineFailure(ctx context.Context, err error) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	var request *url.Error
	if errors.As(err, &request) {
		err = request.Err
	}
	var connection *net.OpError
	if errors.As(err, &connection) {
		err = connection.Err
	}
	return err
}

var localPath = regexp.MustCompile(`(?:\\\\\?\\)?(?:[A-Za-z]:|UNC|\\)\\(?:[A-Za-z]:\\|[^:])*`)

// shortReason shortens a problem that the engine reports. It is for agents, also
// on another PC, which the directories of this one do not concern.
func shortReason(text string) string {
	text = localPath.ReplaceAllLiteralString(strings.TrimPrefix(text, "syncing: "), "…")
	const most = 200
	if letters := []rune(text); len(letters) > most {
		text = "…" + string(letters[len(letters)-most:]) // The cause comes last.
	}
	return text
}

// publishedFolder is what a session knows about how the engine has read a
// folder.
type publishedFolder struct {
	path  string
	rules []string
	early bool              // The rules are from before the engine began to read the folder.
	left  map[string]uint64 // What the engine has read without taking it up, mostly because of a rule. Nil before the first look.
}

// complete tells whether the engine has read the whole folder since its start.
func (p *publishedFolder) complete() bool { return p != nil && p.left != nil }

// noteFolder keeps the rules with which the engine starts to read a folder.
// Other rules can come with an old time, for example from a copy. The engine
// reads the folders that it already has right after its start, so this can be
// too late for them.
func (session *syncSession) noteFolder(folder projects.Folder, early bool) {
	if session.lastPublished(folder) == nil {
		session.forgetFolder(folder.ID)
		session.published.Store(folder.ID, &publishedFolder{path: folder.Path, rules: shareRules(folder.Path), early: early})
	}
}

// forgetFolder drops what a session knows about a folder that is gone, in another
// place or gets a new index.
func (session *syncSession) forgetFolder(id string) {
	session.published.Delete(id)
	session.blocked.Delete(id)
	delete(session.folderProblems, id)
}

// lastPublished returns nil for a folder that is new or now in another place.
func (session *syncSession) lastPublished(folder projects.Folder) *publishedFolder {
	if last, ok := session.published.Load(folder.ID); ok && last.(*publishedFolder).path == folder.Path {
		return last.(*publishedFolder)
	}
	return nil
}

// changedSettings counts the changes to the settings of an engine that start
// folders again.
type changedSettings struct {
	mu      sync.Mutex
	count   int
	open    int           // The engine still applies so many.
	applied chan struct{} // Closed once it has applied them all.
}

func (s *changedSettings) change() (applied func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.open == 0 {
		s.applied = make(chan struct{})
	}
	s.count++
	s.open++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.open--; s.open == 0 {
			close(s.applied)
		}
	}
}

// soFar returns their number once the engine has applied them all.
func (s *changedSettings) soFar(ctx context.Context) (int, error) {
	for {
		s.mu.Lock()
		count, open, applied := s.count, s.open, s.applied
		s.mu.Unlock()
		if open == 0 {
			return count, nil
		}
		select {
		case <-applied:
		case <-ctx.Done():
			return 0, context.Cause(ctx)
		}
	}
}

// withScans is for an action that relies on scans. A change to the settings,
// such as a new member, makes the engine start folders again. That ends their
// scans, and the engine often reports them as done. fetchAgain waits for such
// actions. The other changes do not, so the action runs again after them.
func (session *syncSession) withScans(ctx context.Context, action func() error) error {
	session.scanning.RLock()
	defer session.scanning.RUnlock()
	for {
		before, err := session.settings.soFar(ctx)
		if err != nil {
			return err
		}
		failed := action()
		after, err := session.settings.soFar(ctx)
		if err != nil || after == before {
			return cmp.Or(failed, err)
		}
	}
}

// awaitFirstScan returns once the engine has read the whole folder since its
// start. Before that it neither knows what was changed earlier nor fetches
// anything. After an error it reads the folder again.
func (session *syncSession) awaitFirstScan(ctx context.Context, folder projects.Folder) error {
	ctx, done := context.WithCancel(ctx)
	defer done()
	var scanned chan error
	for {
		state, err := session.folderState(ctx, folder.ID)
		switch {
		case state.State == "sync-preparing" || state.State == "syncing":
			// It has read the folder, and answers no request before the end of the
			// transfer. "sync-waiting" would not tell, because it can come earlier.
			return nil
		case err != nil && state.State != "error":
			return err
		case scanned == nil && session.replaced(folder):
			return errFolderPaused
		case scanned == nil:
			scanned = make(chan error, 1)
			go func() { scanned <- session.scan(ctx, folder.ID, []string{".stfolder"}) }()
		}
		select {
		case err := <-scanned:
			return err
		case <-time.After(300 * time.Millisecond):
		}
	}
}

// awaitRules returns once the engine has applied the rules for what this PC
// shares to the whole folder. Before that it does not miss every file that is
// missing here.
func (session *syncSession) awaitRules(ctx context.Context, folder projects.Folder) error {
	rules, changed := session.rulesChanged(folder)
	switch {
	case changed:
		_, _, err := session.publishFolder(ctx, folder) // With a full scan.
		return err
	case session.lastPublished(folder).complete():
		return nil
	}
	// They can have changed while Syncworking was closed.
	if err := session.withScans(ctx, func() error { return session.awaitFirstScan(ctx, folder) }); err != nil {
		return err
	}
	session.published.Store(folder.ID, &publishedFolder{path: folder.Path, rules: rules, left: make(map[string]uint64)})
	return nil
}

// publishFolder makes everything saved in the folder known to the engine and
// returns the state that has it. Peers get the files right after. unread names
// files that the engine could not read, mostly because a program has them open.
//
// The engine's file watcher waits for three seconds and can lose changes on a
// busy PC, and the engine takes nine seconds to read 20,000 files again, even
// when nothing has changed. So this only has it read what differs from its
// index. No time tells what is new, because copies keep those of the original.
func (session *syncSession) publishFolder(ctx context.Context, folder projects.Folder) (sequence int64, unread []string, err error) {
	var read publishedFolder
	if err := session.withScans(ctx, func() (err error) {
		read, sequence, unread, err = session.readChanges(ctx, folder)
		return err
	}); err != nil {
		return 0, nil, err
	}
	session.published.Store(folder.ID, &read)
	return sequence, unread, nil
}

func (session *syncSession) readChanges(ctx context.Context, folder projects.Folder) (next publishedFolder, sequence int64, unread []string, err error) {
	state, err := session.folderState(ctx, folder.ID)
	if err != nil && state.State != "error" {
		return next, 0, nil, err
	}
	last := session.lastPublished(folder)
	first := !last.complete()
	if first || state.State == "error" {
		if err := session.awaitFirstScan(ctx, folder); err != nil {
			return next, 0, nil, err
		}
	}
	rules, everything := session.rulesChanged(folder)
	var left map[string]uint64
	if !first && !everything {
		left = last.left
	}
	// It may be able to read these by now.
	if unread, err = session.unreadFiles(ctx, folder.ID); err != nil {
		return next, 0, nil, err
	}
	next = publishedFolder{path: folder.Path, rules: rules}
	offered := make(map[string]uint64)
	// Every further look shows what the engine has not taken up. That can also be
	// the content of a directory that it has renamed, as it does with names that a
	// Mac has written into an archive.
	for scans := 0; ; scans++ {
		found, count, err := session.differences(ctx, folder, rules)
		if session.replaced(folder) {
			return next, 0, nil, errFolderPaused
		}
		if err != nil {
			// The engine finds everything itself, but slowly.
			if err := session.scan(ctx, folder.ID, []string{""}); err != nil {
				return next, 0, nil, err
			}
			next.left = make(map[string]uint64)
			break
		}
		paths, edits := unread, 0
		next.left = make(map[string]uint64)
		for path, here := range found {
			switch before, again := offered[path]; {
			case again:
				next.left[path] = before // It can have changed once more.
			case left[path] == here.digest:
				next.left[path] = here.digest
			default:
				if !slices.Contains(unread, path) {
					paths = append(paths, path)
				}
				if here.edit {
					edits++
				}
			}
		}
		if scans == 10 || len(paths) == 0 && !everything {
			break
		}
		for _, path := range paths {
			offered[path] = found[path].digest
		}
		few := len(paths) <= 10
		// One path takes the engine as long as ten entries of a full scan.
		if everything || !few && len(paths) > count/10 {
			paths = []string{""}
		}
		if err := session.scan(ctx, folder.ID, paths); err != nil {
			return next, 0, nil, err
		}
		if few && edits == len(paths) {
			break
		}
		unread, everything = nil, false
	}
	if state, err = session.folderState(ctx, folder.ID); err != nil {
		return next, 0, nil, err
	}
	if unread, err = session.unreadFiles(ctx, folder.ID); err != nil {
		return next, 0, nil, err
	}
	for _, path := range unread {
		delete(next.left, path) // The engine forgets its errors when the folder starts again.
	}
	return next, state.Sequence, unread, nil
}

// replaced reports whether another directory has taken the place of a folder. The
// engine must not read it, because it would take what is missing there for
// deleted. The app also pauses such a folder by itself, but it only looks every
// ten seconds.
func (session *syncSession) replaced(folder projects.Folder) bool {
	identities, err := readFolderIdentities(filepath.Dir(session.manifestDir))
	if err != nil {
		return false
	}
	directory, err := realpath.ResolveKeepingDrive(folder.Path)
	return err == nil && identities.replaced(folder.ID, directory)
}

// unreadFiles returns what the engine has not been able to read.
func (session *syncSession) unreadFiles(ctx context.Context, folder string) (names []string, err error) {
	problems, err := session.problems(ctx, folder)
	for name, reason := range problems {
		if !strings.HasPrefix(reason, "syncing: ") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	return names, err
}

// rulesChanged reads what this PC does not share, and tells whether the engine
// may not have applied it to all files yet. It does that only in a full scan.
func (session *syncSession) rulesChanged(folder projects.Folder) (rules []string, changed bool) {
	rules = shareRules(folder.Path)
	last := session.lastPublished(folder)
	if last != nil && (last.early || last.complete() || !slices.Equal(last.rules, rules)) {
		return rules, !slices.Equal(last.rules, rules)
	}
	// They can have changed between the start of the engine and the note.
	file, err := os.Stat(filepath.Join(folder.Path, ".stignore"))
	return rules, err == nil && file.ModTime().After(session.started)
}

// shareRules reads what this PC does not share of a folder.
//
// The engine could tell that as well. But then it would take note of a change
// without reading the folder again, as it otherwise does by itself.
func shareRules(folder string) (rules []string) {
	for files := []string{".stignore"}; len(files) > 0 && len(rules) < 10000; files = files[1:] {
		data, _ := os.ReadFile(filepath.Join(folder, files[0]))
		for line := range strings.Lines(string(data)) {
			line = strings.TrimSpace(line)
			rules = append(rules, line)
			if included, ok := strings.CutPrefix(line, "#include "); ok {
				files = append(files, filepath.FromSlash(included))
			}
		}
	}
	return rules
}

// differences compares the folder with the index. count is the number of files
// and directories.
func (session *syncSession) differences(ctx context.Context, folder projects.Folder, rules []string) (found map[string]difference, count int, err error) {
	c := folderComparison{skip: ignoredNames(rules), found: make(map[string]difference)}
	asked := 0
	c.known = func(relative string, here *folderEntry) bool {
		if asked++; asked > 200 {
			return false
		}
		local, ok := session.indexedFile(folder.ID, filepath.ToSlash(relative))
		return ok && !here.directory && local.Size == here.size && sameTime(here.written, local.Modified)
	}
	var index []indexEntry
	answered := make(chan error, 1)
	go func() {
		var err error
		if c.needed, err = session.missing(ctx, folder.ID); err == nil {
			err = session.wait(ctx, http.MethodGet, "db/browse?"+url.Values{"folder": {folder.ID}}.Encode(), &index)
		}
		answered <- err
	}()
	here, err := readFolder(folder.Path, c.skip)
	if err := cmp.Or(<-answered, err); err != nil {
		return nil, 0, err
	}
	c.compare(".", here.root, index)
	return c.found, here.count, nil
}

// scan has the engine read paths again and returns when it has done so.
func (session *syncSession) scan(ctx context.Context, folder string, paths []string) error {
	for len(paths) > 0 {
		// They are a part of the address, which can have a megabyte.
		query, length := url.Values{"folder": {folder}}, 0
		for ; len(paths) > 0 && length < 100<<10; paths = paths[1:] {
			query.Add("sub", paths[0])
			length += len(url.QueryEscape(paths[0]))
		}
		if err := session.wait(ctx, http.MethodPost, "db/scan?"+query.Encode(), nil); err != nil {
			return err
		}
	}
	return nil
}

// ignoredNames recognizes most of what the project does not share, such as
// node_modules, without reading it. The engine applies all rules itself.
func ignoredNames(rules []string) func(relative string) bool {
	names, rooted := map[string]bool{}, map[string]bool{".stfolder": true, ".stversions": true, ".stignore": true}
	var patterns []string
	for _, rule := range rules {
		for strings.HasPrefix(rule, "(?d)") || strings.HasPrefix(rule, "(?i)") {
			rule = rule[len("(?d)"):]
		}
		if strings.HasPrefix(rule, "!") || strings.HasPrefix(rule, "#") {
			break // A later rule can apply to a part of what this one shares.
		}
		rule = strings.TrimSuffix(rule, "{,~*}")
		path, fromRoot := strings.CutPrefix(rule, "/")
		switch {
		case rule == "" || strings.HasPrefix(rule, "//") || strings.ContainsAny(rule, `[]{}\()`):
		case strings.ContainsAny(rule, "*?"):
			if !strings.Contains(rule, "/") {
				patterns = append(patterns, rule)
			}
		case fromRoot:
			rooted[filepath.FromSlash(path)] = true
		case !strings.Contains(rule, "/"):
			names[rule] = true
		}
	}
	return func(relative string) bool {
		name := filepath.Base(relative)
		return names[name] || rooted[relative] || slices.ContainsFunc(patterns, func(pattern string) bool {
			matches, _ := filepath.Match(pattern, name)
			return matches
		})
	}
}

// neededFile is a file or directory whose latest version is not here yet.
type neededFile struct {
	version    string
	modifiedBy string // The beginning of a device ID.
	deleted    bool
}

// missing lists what the engine still has to fetch or delete, by path.
func (session *syncSession) missing(ctx context.Context, folder string) (map[string]neededFile, error) {
	state, err := session.folderState(ctx, folder)
	if err != nil || state.NeedTotalItems == 0 {
		return nil, err
	}
	files, _, err := session.needed(ctx, folder, "", state.NeedTotalItems)
	return files, err
}

// lacking lists what a peer still has to fetch or delete, as far as this PC
// knows. Nobody gets that from there.
func (session *syncSession) lacking(ctx context.Context, folder, device string) (files map[string]neededFile, complete bool, err error) {
	var state struct{ NeedItems, NeedDeletes int }
	query := url.Values{"folder": {folder}, "device": {device}}
	if err := session.wait(ctx, http.MethodGet, "db/completion?"+query.Encode(), &state); err != nil {
		return nil, false, err
	}
	return session.needed(ctx, folder, device, state.NeedItems+state.NeedDeletes)
}

// needed lists what a device, or this PC without one, has to fetch or delete.
// items is about their number.
func (session *syncSession) needed(ctx context.Context, folder, device string, items int) (files map[string]neededFile, complete bool, err error) {
	type file struct {
		Name, ModifiedBy string
		Version          []string
		Deleted          bool
	}
	var need struct{ Progress, Queued, Rest, Files []file }
	// Without a number the engine lists at most 65,536 files. It sets memory
	// aside for as many as it is asked for.
	most := min(items+1000, 1<<17)
	endpoint, query := "db/need?", url.Values{"folder": {folder}, "perpage": {fmt.Sprint(most)}}
	if device != "" {
		endpoint = "db/remoteneed?"
		query.Set("device", device)
	}
	if err := session.wait(ctx, http.MethodGet, endpoint+query.Encode(), &need); err != nil {
		return nil, false, err
	}
	files = make(map[string]neededFile)
	for _, f := range slices.Concat(need.Progress, need.Queued, need.Rest, need.Files) {
		files[filepath.FromSlash(f.Name)] = neededFile{strings.Join(f.Version, " "), f.ModifiedBy, f.Deleted}
	}
	return files, len(files) < most, nil
}

// problems tells what the engine has failed to do, by path.
func (session *syncSession) problems(ctx context.Context, folder string) (map[string]string, error) {
	var failed struct {
		Errors []struct{ Path, Error string }
	}
	if err := session.wait(ctx, http.MethodGet, "folder/errors?"+url.Values{"folder": {folder}}.Encode(), &failed); err != nil {
		return nil, err
	}
	reasons := make(map[string]string, len(failed.Errors))
	for _, e := range failed.Errors {
		reasons[filepath.FromSlash(e.Path)] = e.Error
	}
	return reasons, nil
}

// folderLack names what this PC does not have of a peer's folder state.
type folderLack struct {
	coming   []string          // On its way.
	blocked  map[string]string // The engine cannot write it now, for this reason.
	restless []string          // It changes again before it has arrived.
	kept     []string          // The peer has deleted it, and the engine cannot do that here.
}

// files names some of the files that a command could miss.
func (l folderLack) files() []string {
	var blocked []string
	for _, name := range slices.Sorted(maps.Keys(l.blocked)) {
		blocked = append(blocked, fmt.Sprintf("%s (%s)", name, shortReason(l.blocked[name])))
	}
	return some(slices.Concat(blocked, l.coming, l.restless))
}

func (l folderLack) count() int { return len(l.coming) + len(l.blocked) + len(l.restless) }

func some(names []string) []string { return names[:min(5, len(names))] }

// folderWait is for the files of a peer's folder state. Those that were missing
// when the state had arrived belong to it, and what changes after that does not.
type folderWait struct {
	folder   projects.Folder
	device   string // The peer.
	sequence int64  // Its state.
	// results counts only what the peer has changed itself and what was not
	// missing before. Without it, everything counts that the peer has.
	results bool
	before  map[string]neededFile

	since  time.Time
	listed bool // Completely.
	files  map[string]*awaitedFile
}

type awaitedFile struct {
	version string
	changes int
}

// lacks compares what was missing at first with what is missing now.
func (session *syncSession) lacks(ctx context.Context, items int, wait *folderWait) (l folderLack, err error) {
	needed, complete, err := session.needed(ctx, wait.folder.ID, "", items)
	if err != nil {
		return l, err
	}
	reasons, err := session.problems(ctx, wait.folder.ID)
	if err != nil {
		return l, err
	}
	if !wait.listed {
		if err := session.await(ctx, wait, needed); err != nil {
			return l, err
		}
		wait.listed = complete
	}
	asked := 0
	for path, awaited := range wait.files {
		now, missing := needed[path]
		if !missing && !complete {
			// It can also be behind the end of the list.
			asked++
			now.version, missing = awaited.version, asked > 200 || !session.hasLatest(ctx, wait.folder.ID, path)
		}
		if !missing {
			delete(wait.files, path)
			continue
		}
		if now.version != awaited.version {
			awaited.version = now.version
			awaited.changes++
		}
		name := filepath.ToSlash(path)
		reason, failed := reasons[path]
		switch {
		case failed && now.deleted:
			l.kept = append(l.kept, name)
		case awaited.changes >= 3 && time.Since(wait.since) > restlessTime:
			l.restless = append(l.restless, name)
		case failed:
			if l.blocked == nil {
				l.blocked = make(map[string]string)
			}
			l.blocked[name] = reason
		default:
			l.coming = append(l.coming, name)
		}
	}
	if !wait.listed && len(wait.files) == 0 {
		return l, errors.New("the engine needs too many files to list them")
	}
	for _, names := range [][]string{l.coming, l.restless, l.kept} {
		slices.Sort(names)
	}
	return l, nil
}

// hasLatest tells whether this PC has the latest version of a file, or has
// deleted it like the others.
func (session *syncSession) hasLatest(ctx context.Context, folder, path string) bool {
	var index indexedVersions
	query := url.Values{"folder": {folder}, "file": {filepath.ToSlash(path)}}
	err := session.wait(ctx, http.MethodGet, "db/file?"+query.Encode(), &index)
	return err == nil && !index.awaited()
}

// await adds the missing files that belong to the state of the peer. Someone
// else can have announced a file and left before the peer had it.
func (session *syncSession) await(ctx context.Context, wait *folderWait, needed map[string]neededFile) (err error) {
	var lacked map[string]neededFile // By the peer.
	complete := false
	for path, file := range needed {
		if wait.files[path] != nil {
			continue
		}
		if made := strings.HasPrefix(wait.device, file.modifiedBy); wait.results {
			if !made || wait.before[path].version == file.version {
				continue
			}
		} else if !made {
			if lacked == nil {
				if lacked, complete, err = session.lacking(ctx, wait.folder.ID, wait.device); err != nil {
					return err
				}
			}
			if _, missing := lacked[path]; missing || !complete {
				continue
			}
		}
		wait.files[path] = &awaitedFile{version: file.version}
	}
	return nil
}

// awaitFolder returns once this PC has the files of a peer's folder state. It
// passes on what is missing, and gives up when ctx ends or the engine gets no
// further for the given time.
func (session *syncSession) awaitFolder(ctx context.Context, wait folderWait, patience time.Duration, missing func(folderLack)) (last folderLack, err error) {
	const interval = 100 * time.Millisecond
	wait.files = make(map[string]*awaitedFile)
	tried := make(map[string]bool)
	moved := time.Now()
	var before folderState
	for {
		pause := interval
		state, err := session.folderState(ctx, wait.folder.ID)
		switch {
		case state.State == "error" || errors.Is(err, errFolderPaused):
			return last, err
		case err != nil || state.RemoteSequence[wait.device] < wait.sequence:
		case wait.since.IsZero():
			// The engine reads its need before the sequence. This answer can
			// combine the new sequence with the old need.
			moved, pause = time.Now(), 0
			wait.since = moved
		case state.NeedTotalItems == 0:
			return folderLack{}, nil
		default:
			asked := time.Now()
			if now, err := session.lacks(ctx, state.NeedTotalItems, &wait); err == nil {
				if len(now.coming)+len(now.blocked) == 0 {
					return now, nil
				}
				if len(now.blocked) > 0 {
					session.fetchOnceFree(wait.folder, now.blocked, tried)
				}
				if now.count() != last.count() || len(now.blocked) != len(last.blocked) {
					missing(now)
				}
				last = now
			}
			pause = max(interval, 4*time.Since(asked)) // The list can be long.
		}
		if err == nil {
			// The engine can also be busy with files that nobody waits for here.
			busy := state.State != "idle" || state.NeedBytes != before.NeedBytes || state.NeedTotalItems != before.NeedTotalItems
			if busy && (last.count() == 0 || len(last.coming) > 0) {
				moved = time.Now()
			}
			before = state
		}
		if time.Since(moved) > patience {
			return last, errFilesStalled
		}
		select {
		case <-session.done:
			return last, errProjectClosed
		case <-ctx.Done():
			return last, context.Cause(ctx)
		case <-time.After(pause):
		}
	}
}
