package desktop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentworker"
	"github.com/dbwodlf3/Syncworking/internal/atomicfile"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/hostload"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
	"github.com/dbwodlf3/Syncworking/internal/realpath"
)

// SessionSettings is private to this installation and folder. Only the desktop
// owner (or the administrator of a headless machine) can enable accounts.
// No MCP endpoint exposes home directories or writes this configuration.
type SessionSettings struct {
	Auto     bool             `json:"auto"`
	Limit    int              `json:"limit"`
	Helpers  bool             `json:"helpers"`
	Accounts []SessionAccount `json:"accounts"`
}

type SessionAccount struct {
	Provider   string   `json:"provider"`
	Alias      string   `json:"alias"`
	Home       string   `json:"home,omitempty"`
	Enabled    bool     `json:"enabled"`
	Slots      int      `json:"slots"`
	DailyLimit int      `json:"daily_limit"`
	Timeout    int      `json:"timeout_seconds"`
	Tags       []string `json:"tags,omitempty"`
}

var sessionProviders = map[string]string{"codex": "Codex", "claude": "Claude", "antigravity": "Antigravity"}
var sessionTag = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,39}$`)

func (a SessionAccount) profile() handoff.AgentProfile {
	return handoff.AgentProfile{Tool: sessionProviders[a.Provider], AccountAlias: a.Alias}
}

func (s SessionSettings) valid() bool {
	if s.Limit < 1 || s.Limit > 8 || len(s.Accounts) > 12 {
		return false
	}
	aliases := map[string]bool{}
	for _, a := range s.Accounts {
		name := a.Provider + "/" + strings.ToLower(a.Alias)
		if sessionProviders[a.Provider] == "" || a.Alias == "" || !a.profile().Valid() || aliases[name] || a.Slots < 1 || a.Slots > 4 ||
			a.DailyLimit < 1 || a.DailyLimit > 1000 || a.Timeout < 30 || a.Timeout > 1800 || len(a.Tags) > 14 ||
			(a.Home != "" && (!filepath.IsAbs(a.Home) || a.Provider == "antigravity")) {
			return false
		}
		if slices.ContainsFunc(a.Tags, func(tag string) bool { return !sessionTag.MatchString(tag) }) {
			return false
		}
		aliases[name] = true
	}
	return true
}

func (d *Desktop) accountDirectory() string { return filepath.Join(d.stateDir, "agent-sessions") }

func (d *Desktop) settingsPath(project, folder string) string {
	return filepath.Join(d.accountDirectory(), project+"."+folder+".local.json")
}

func (d *Desktop) readSessionSettings(project, folder string) (SessionSettings, error) {
	defaults := SessionSettings{Limit: 3, Accounts: []SessionAccount{}}
	if d.stateDir == "" {
		return defaults, nil
	}
	var settings SessionSettings
	found, err := manifest.Read(d.settingsPath(project, folder), &settings)
	if err != nil {
		return defaults, err
	}
	if !found {
		return defaults, nil
	}
	if !settings.valid() {
		return defaults, errors.New("invalid local agent session settings")
	}
	return settings, nil
}

func (d *Desktop) SessionSettings(project, folder string) (SessionSettings, error) {
	if _, err := d.projectHandoffSession(project, folder); err != nil {
		return SessionSettings{}, err
	}
	return d.readSessionSettings(project, folder)
}

func safeSessionPath(dir string, shares []string) bool {
	resolved, err := projects.ResolveFolderPath(dir)
	if err != nil || !filepath.IsAbs(dir) {
		return false
	}
	for _, share := range shares {
		if share == "" {
			continue
		}
		physical, err := projects.ResolveFolderPath(share)
		if err != nil {
			physical = share
		}
		if projects.FoldersOverlap(dir, share) || projects.FoldersOverlap(resolved, physical) {
			return false
		}
	}
	return true
}

func (a SessionAccount) binding(shares []string) (string, string, error) {
	home := a.Home
	if home == "" {
		base, err := os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
		switch a.Provider {
		case "codex":
			home = filepath.Join(base, ".codex")
		case "claude":
			home = filepath.Join(base, ".claude")
		case "antigravity":
			home = filepath.Join(base, ".gemini", "antigravity-cli")
		}
	}
	if !safeSessionPath(home, shares) {
		return "", "", errors.New("shared login directory")
	}
	if a.Home != "" {
		info, err := os.Stat(home)
		if err != nil || !info.IsDir() {
			return "", "", errors.New("missing login directory")
		}
	}
	resolved, err := realpath.ResolveKeepingDrive(home)
	if err != nil {
		resolved = filepath.Clean(home)
	}
	if runtime.GOOS == "windows" {
		resolved = strings.ToLower(resolved)
	}
	// The same login cannot gain extra slots by using two nicknames, a link
	// to its directory or a second registered folder.
	return manifest.ScopedID("account", a.Provider, resolved), a.Home, nil
}

func (d *Desktop) SetSessionSettings(project, folder string, settings SessionSettings) error {
	if _, err := d.projectHandoffSession(project, folder); err != nil {
		return err
	}
	if !settings.valid() {
		return errors.New("계정 별칭, 도구, 경로와 실행 한도를 확인하세요")
	}
	shares, err := d.registeredProgramRoots()
	if err != nil {
		return err
	}
	dir := d.accountDirectory()
	if d.stateDir == "" || !safeSessionPath(dir, shares) {
		return errors.New("세션 설정은 공유 폴더 밖에 보관하세요")
	}
	homes := map[string]bool{}
	for _, a := range settings.Accounts {
		key, _, err := a.binding(shares)
		if err != nil || homes[key] {
			return errors.New("계정마다 공유 폴더 밖의 서로 다른 로그인 폴더를 지정하세요")
		}
		homes[key] = true
	}
	if raw, err := json.Marshal(settings); err != nil || len(raw) > manifest.MaxRecordBytes {
		return errors.New("계정 별칭, 도구, 경로와 실행 한도를 확인하세요")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	d.coordinationMu.Lock()
	defer d.coordinationMu.Unlock()
	return atomicfile.WriteJSON(d.settingsPath(project, folder), settings)
}

type sessionPool struct {
	// The isolated two-PC tests use native fixture executables and per-PC load.
	clients func([]string) map[string]agentworker.Installation
	load    func() *hostload.Snapshot
	gpu     handoff.GPUReading
	gpuAt   time.Time
	mu      sync.Mutex
	active  map[string]int
	logins  map[string]sessionLogin
	probing map[string]bool
}
type sessionLogin struct {
	exe      string
	ok       bool
	at       time.Time
	headroom handoff.ProviderHeadroom
}

type accountUsage struct {
	Day      string    `json:"day"`
	Calls    int       `json:"calls"`
	Cooldown time.Time `json:"cooldown,omitzero"`
}

func readUsage(file string, now time.Time) (accountUsage, error) {
	// A missing file starts a new budget. A damaged file must not grant
	// more calls or be overwritten with a new counter.
	usage := accountUsage{Calls: -1}
	found, err := manifest.Read(file, &usage)
	if err != nil {
		return accountUsage{}, err
	}
	day := now.UTC().Format(time.DateOnly)
	if !found {
		return accountUsage{Day: day}, nil
	}
	if _, err := time.Parse(time.DateOnly, usage.Day); err != nil || usage.Calls < 0 || usage.Day > day {
		return accountUsage{}, errors.New("invalid daily usage record")
	}
	if usage.Day != day {
		usage.Day, usage.Calls = day, 0
	}
	return usage, nil
}

// One slow provider must not delay file delivery or cancel processing for
// another PC. Probe at most two accounts at once and cache the last reading.
func (p *sessionPool) login(ctx context.Context, dir, key string, cli agentworker.SessionClient) sessionLogin {
	p.mu.Lock()
	defer p.mu.Unlock()
	last, found := p.logins[key]
	if found && last.exe != cli.Path {
		last = sessionLogin{}
	}
	if last.exe == cli.Path && time.Since(last.at) < 2*time.Minute {
		return last
	}
	if p.probing == nil {
		p.probing = map[string]bool{}
		p.logins = map[string]sessionLogin{}
	}
	if !p.probing[key] && len(p.probing) < 2 {
		p.probing[key] = true
		go func() {
			next := sessionLogin{exe: cli.Path, ok: cli.SignedIn(ctx, dir)}
			if next.ok {
				next.headroom = cli.Headroom(ctx, dir)
			}
			if next.headroom.CheckedAt.IsZero() && last.headroom.Blocked {
				next.headroom = last.headroom
			}
			next.at = time.Now()
			p.mu.Lock()
			delete(p.probing, key)
			p.logins[key] = next
			p.mu.Unlock()
		}()
	}
	if time.Since(last.at) > 5*time.Minute {
		return sessionLogin{}
	}
	return last
}

func (p *sessionPool) seat(key, file string, a SessionAccount, login string) handoff.SessionSeat {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	usage, err := readUsage(file, now)
	seat := handoff.SessionSeat{Status: login, Slots: a.Slots, Running: p.active[key], DailyLimit: a.DailyLimit}
	if err != nil {
		// The window shows the remaining count even while checking a login.
		if login == "ready" {
			seat.Status = "unavailable"
		}
		return seat
	}
	seat.Remaining = max(0, a.DailyLimit-usage.Calls)
	seat.CooldownUntil = usage.Cooldown
	switch {
	case login != "ready":
	case usage.Cooldown.After(now):
		seat.Status = "cooldown"
	case seat.Remaining == 0:
		seat.Status = "quota"
	case seat.Running >= seat.Slots:
		seat.Status = "busy"
	}
	return seat
}

func (p *sessionPool) reserve(key string, limit int) (func(), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.active[key] >= limit {
		return nil, false
	}
	if p.active == nil {
		p.active = map[string]int{}
	}
	p.active[key]++
	return func() { p.mu.Lock(); defer p.mu.Unlock(); p.active[key]-- }, true
}

// Debit before launching the CLI, even if that process later crashes. A
// provider limit pauses that login across folders and survives an app restart.
func (p *sessionPool) debit(file string, limit int) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	usage, err := readUsage(file, now)
	if err != nil {
		return err
	}
	if usage.Calls >= limit || usage.Cooldown.After(now) {
		return agentworker.ErrQuota
	}
	usage.Calls++
	return atomicfile.WriteJSON(file, usage)
}

func (p *sessionPool) pause(file string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	usage, err := readUsage(file, time.Now())
	if err == nil {
		usage.Cooldown = time.Now().UTC().Add(30 * time.Minute)
		_ = atomicfile.WriteJSON(file, usage)
	}
}

func (d *Desktop) sessionServices(ctx context.Context, ws *taskWorkspace, shares []string) ([]handoff.LocalService, error) {
	project, folder := ws.entry.ID, ws.folder.ID
	settings, err := d.readSessionSettings(project, folder)
	if err != nil || !slices.ContainsFunc(settings.Accounts, func(a SessionAccount) bool { return a.Enabled }) {
		return nil, err
	}
	dir := d.accountDirectory()
	if !safeSessionPath(dir, shares) {
		return nil, errors.New("session directory overlaps a share")
	}
	find := d.modelPool.clients
	if find == nil {
		find = agentworker.SessionClients
	}
	clients := find(shares)
	deviceID := d.handoffSession(ws).LocalDeviceID
	online := deviceID() != ""
	var services []handoff.LocalService
	seen := map[string]bool{}
	for _, a := range settings.Accounts {
		if !a.Enabled {
			continue
		}
		key, home, err := a.binding(shares)
		if err != nil || seen[key] {
			return nil, errors.New("check the private login directories")
		}
		seen[key] = true
		client := agentworker.SessionClient{Installation: clients[a.Provider], Home: home}
		status := "missing"
		var login sessionLogin
		if !online {
			status = "paused"
		} else if client.Path != "" {
			login = d.modelPool.login(ctx, dir, key, client)
			switch {
			case login.at.IsZero():
				status = "checking"
			case !login.ok:
				status = "signed_out"
			case login.headroom.Blocked:
				status = "provider_limit"
			default:
				status = "ready"
			}
		}
		file := filepath.Join(dir, "usage-"+key+".local.json")
		seat := d.modelPool.seat(key, file, a, status)
		seat.Provider = login.headroom
		if online {
			seat.GPU = d.modelPool.gpuReading(ctx, shares, false)
		}
		allowed := func() bool {
			if deviceID() == "" {
				return false
			}
			latest, err := d.readSessionSettings(project, folder)
			if err != nil || !slices.ContainsFunc(latest.Accounts, func(item SessionAccount) bool { return reflect.DeepEqual(item, a) }) {
				return false
			}
			roots, err := d.registeredProgramRoots()
			if err != nil || !safeSessionPath(dir, roots) || !client.Outside(roots) {
				return false
			}
			binding, _, err := a.binding(roots)
			return err == nil && binding == key
		}
		model := &handoff.ModelService{
			GPU:      func(ctx context.Context) handoff.GPUReading { return d.modelPool.gpuReading(ctx, shares, true) },
			Identity: manifest.ScopedID("seat", key, a.Alias), Profile: a.profile(), Seat: seat, Directory: dir, Timeout: time.Duration(a.Timeout) * time.Second,
			AllowHelpers: settings.Auto && settings.Helpers, Allowed: allowed,
			Reserve: func() (func(), bool) {
				if status != "ready" || seat.Status != "ready" || !allowed() {
					return nil, false
				}
				return d.modelPool.reserve(key, a.Slots)
			},
			Run: func(ctx context.Context, turn handoff.ModelTurn) (string, error) {
				if ctx.Err() != nil || !allowed() || !client.SignedIn(ctx, dir) || ctx.Err() != nil {
					return "", errors.New("login unavailable")
				}
				if d.modelPool.login(ctx, dir, key, client).headroom.Blocked {
					return "", agentworker.ErrQuota
				}
				if err := d.modelPool.debit(file, a.DailyLimit); err != nil {
					return "", err
				}
				text, err := client.Run(ctx, dir, turn)
				if errors.Is(err, agentworker.ErrQuota) {
					d.modelPool.pause(file)
				}
				return text, err
			},
		}
		tags := append(slices.Clone(a.Tags), a.Provider, runtime.GOOS)
		services = append(services, handoff.LocalService{Kind: handoff.ModelSession, Name: a.profile().Tool, Tags: tags, Model: model,
			Capabilities: fmt.Sprintf("New text or code session, %d s per run", a.Timeout)})
	}
	return services, nil
}
