package desktop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
	"golang.org/x/sys/unix"
)

type AgentOptions struct {
	StateDir, Workspace, InviteFile, Name, Syncthing string
	SyncPort, APIPort                                int
}

// RunAgent owns a single guest profile until shutdown. Enrollment and reopen
// use the same project and Syncthing state transitions as a desktop guest.
func RunAgent(ctx context.Context, options AgentOptions, ignoreTemplate string, logger *log.Logger) error {
	if options.SyncPort < 1 || options.SyncPort > 65535 {
		return errors.New("sync-port must be between 1 and 65535")
	}
	if options.APIPort < -1 || options.APIPort > 65535 || options.APIPort == options.SyncPort {
		return errors.New("api-port must be 0 or a port between 1 and 65535 distinct from sync-port")
	}
	if !filepath.IsAbs(options.StateDir) || !filepath.IsAbs(options.Workspace) {
		return errors.New("state-dir and workspace must be absolute paths")
	}
	if options.Name != "" && !projects.ValidLabel(options.Name) {
		return errors.New("name must be a device label of 1 to 100 characters")
	}
	if err := os.MkdirAll(options.StateDir, 0700); err != nil {
		return err
	}
	stateDir, err := realpath.Resolve(options.StateDir)
	if err != nil {
		return err
	}
	dir, err := os.Open(stateDir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return fmt.Errorf("cannot lock agent state directory %s: %w", stateDir, err)
	}
	if err := os.MkdirAll(options.Workspace, 0700); err != nil {
		return err
	}
	workspace, err := realpath.Resolve(options.Workspace)
	if err != nil {
		return err
	}
	if projects.FoldersOverlap(stateDir, workspace) {
		return errors.New("state-dir and workspace must be separate directories")
	}
	store := projects.Store{Directory: filepath.Join(stateDir, "projects"), FolderRoot: workspace}
	if err := os.MkdirAll(store.Directory, 0700); err != nil {
		return err
	}
	profiles := filepath.Join(stateDir, "profiles")
	ignoreTemplate = ignoreTemplateFor("linux", ignoreTemplate)
	engine := &syncEngine{root: profiles, syncPort: options.SyncPort, ignoreTemplate: ignoreTemplate}
	if options.Name != "" {
		engine.deviceName = func() string { return options.Name }
	}
	app := &App{store: store, engine: engine}
	defer app.Stop()
	service := &Desktop{root: profiles, library: store.Directory, joinRoot: workspace, stateDir: stateDir, done: make(chan struct{}), supervisedGuest: app, ignoreTemplate: ignoreTemplate}
	engine.activityIndexes = &service.activityIndexes
	defer service.activityIndexes.close()
	if options.APIPort != 0 {
		server, err := startAgentAPI(service, stateDir, strconv.Itoa(max(0, options.APIPort)))
		if err != nil {
			return err
		}
		defer server.Close()
		scannerDone := make(chan struct{})
		go func() {
			defer close(scannerDone)
			service.monitorFileConflicts()
		}()
		defer func() {
			close(service.done)
			<-scannerDone
		}()
		logger.Printf("local agent API listening at %s", server.Addr)
	}
	stopReceiver, err := service.startReceiver(stateDir, options.APIPort != 0)
	if err != nil {
		return err
	}
	defer stopReceiver()
	state, err := openAgentProject(ctx, app, &options, logger)
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return nil
		}
		return err
	}
	engine.mu.Lock()
	session := engine.active
	engine.mu.Unlock()
	if !state.Sync.Running || session == nil {
		return errors.New("Syncthing stopped during startup")
	}
	logAgentState(logger, state)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	lastError := ""
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-session.done:
			return fmt.Errorf("Syncthing exited unexpectedly (log %s)", filepath.Join(filepath.Dir(session.manifestDir), "launcher.log"))
		case <-ticker.C:
			if state.WaitingID != "" {
				var next DesktopState
				next, err = app.CheckJoin()
				if errors.Is(err, errAdmissionClosed) || (err != nil && session.exited()) {
					return err
				}
				if err == nil {
					state = next
					if state.Entry != nil {
						logAgentState(logger, state)
					}
				}
			} else {
				err = errors.Join(app.refresh(), followInvitation(app, state.Entry, &options, logger), pollAgentReconnect(ctx, service, app, logger))
			}
			if err != nil {
				if message := err.Error(); message != lastError {
					logger.Printf("retrying: %v", err)
					lastError = message
				}
			} else {
				lastError = ""
			}
		}
	}
}

// openAgentProject opens the registered project, or joins one with the
// invitation file, which is then done with.
func openAgentProject(ctx context.Context, app *App, options *AgentOptions, logger *log.Logger) (DesktopState, error) {
	catalog, err := app.store.Catalog()
	if err != nil {
		return DesktopState{}, err
	}
	if len(catalog.Unreadable) != 0 {
		project := catalog.Unreadable[0]
		return DesktopState{}, fmt.Errorf("cannot read the saved project: %s. Restore %s, or delete it and join again with a new invitation", project.Reason, project.File)
	}
	entries := catalog.Projects
	if len(entries) != 0 {
		if len(entries) != 1 || entries[0].Role != "guest" {
			return DesktopState{}, errors.New("state-dir must contain a single agent project")
		}
		return app.OpenProject(entries[0].ID, options.Syncthing)
	}
	if options.InviteFile == "" {
		return DesktopState{}, errors.New("first start requires -invite-file with a Manager connection code")
	}
	logger.Printf("waiting for an invitation in %s", options.InviteFile)
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		code, err := readAgentInvitation(options.InviteFile)
		if err == nil {
			options.InviteFile = ""
			return app.joinInSpace(projects.DefaultSpaceID, code, options.Syncthing, "")
		}
		if !errors.Is(err, os.ErrNotExist) {
			return DesktopState{}, err
		}
		select {
		case <-ctx.Done():
			return DesktopState{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

// A registered agent asks for admission again when its invitation file holds a
// new code for the same project. That can be the code of another Manager, or of
// the current one after it revoked this device. The file often still has the
// code that the agent enrolled with. It has expired and leaves the project as
// it is. Every start reads the file once, but a first scan can keep the engine
// too busy to take the request yet.
func followInvitation(app *App, entry *projects.Entry, options *AgentOptions, logger *log.Logger) error {
	if options.InviteFile == "" {
		return nil
	}
	code, err := readAgentInvitation(options.InviteFile)
	if expires := time.Unix(code.Expires, 0); err == nil && followsInviter(*entry, code) && !time.Now().Before(expires) {
		// The Manager would refuse it. This clock can also be ahead.
		err = fmt.Errorf("the code of the current Manager expired at %s on this device's clock", expires.Format(time.DateTime))
	}
	if err == nil && code.ProjectID != entry.Project.ID {
		err = errors.New("the code belongs to another project")
	}
	var request *pendingReconnect
	if err == nil {
		request, err = app.requestReconnect(code)
	}
	if engineBusy(err) {
		return err
	}
	options.InviteFile = ""
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		logger.Printf("ignoring the invitation file: %v", err)
	default:
		logger.Printf("asking Manager %s to approve device %s", code.DeviceID, request.deviceID)
	}
	return nil
}

// A request to another Manager leaves the current registration syncing until it
// is approved, and also if it is declined or expires.
func pollAgentReconnect(ctx context.Context, service *Desktop, app *App, logger *log.Logger) error {
	app.mu.Lock()
	request := app.reconnect
	app.mu.Unlock()
	var err error
	if request != nil {
		// Checking large folders takes minutes. Stopping the engine ends it.
		result := make(chan error, 1)
		go func() { result <- service.pollReconnect(app) }()
		select {
		case <-ctx.Done():
			return nil
		case err = <-result:
		}
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.reconnect != nil {
		if !app.reconnect.needsAnswer() {
			return err
		}
		// Nobody is here to agree that the other PCs lose these files too.
		app.joinError = fmt.Sprintf("reconnecting would delete %d items on the other PCs that were deleted here", app.reconnect.deletions)
		app.reconnect = nil
	}
	switch {
	case app.joinError != "":
		logger.Printf("the request for approval ended: %s", app.joinError)
		app.joinError = ""
	case request == nil || app.active == nil:
	case request.approved:
		logger.Printf("approved by Manager %s", request.code.DeviceID)
	default:
		logger.Printf("already connected to Manager %s", request.code.DeviceID)
	}
	return nil
}

func readAgentInvitation(path string) (connectionCode, error) {
	file, err := os.OpenFile(path, os.O_RDONLY|unix.O_NONBLOCK, 0)
	if err != nil {
		return connectionCode{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return connectionCode{}, err
	}
	if !info.Mode().IsRegular() {
		return connectionCode{}, errors.New("invite-file must be a regular file")
	}
	const limit = maxCodeLength + 2 // Allow a trailing CRLF.
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		return connectionCode{}, err
	}
	if len(data) > limit {
		return connectionCode{}, errors.New("invitation file is too large")
	}
	code, err := parseCode(string(data))
	if err == nil && code.VerifyGuest {
		return connectionCode{}, errors.New("use Create connection code on the Manager to enroll a headless agent")
	}
	return code, err
}

func logAgentState(logger *log.Logger, state DesktopState) {
	if state.WaitingID != "" {
		logger.Printf("waiting for Manager approval of device %s", state.WaitingID)
		return
	}
	logger.Printf("syncing project %q as device %s", state.Entry.Label(), state.Sync.DeviceID)
	for _, folder := range state.Entry.Project.Folders {
		logger.Printf("project folder %q: %s", folder.Name, folder.Path)
	}
}
