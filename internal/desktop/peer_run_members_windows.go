package desktop

import (
	"cmp"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// lendingProjects includes those whose registration cannot be read. Their sync
// goes on, and so do the commands in them.
func lendingProjects(catalog projects.Catalog) []projects.Entry {
	entries := slices.Clone(catalog.Projects)
	for _, damaged := range catalog.Unreadable {
		entries = append(entries, projects.EntryFromID(damaged.ID))
	}
	return entries
}

// peerCommands tells, by project and device, what others may run on this PC and
// run now. It does not ask the sync engines. Somebody can want to stop a command
// or to withdraw a permission just while one is too busy to answer.
func (d *Desktop) peerCommands(catalog projects.Catalog) map[string]map[string]PeerCommands {
	result := make(map[string]map[string]PeerCommands)
	for _, entry := range lendingProjects(catalog) {
		devices := d.lent.running(entry.ID)
		profile := filepath.Dir(d.projectManifestDir(entry))
		files, _ := os.ReadDir(runDecisions(profile))
		for _, file := range files {
			device := strings.TrimSuffix(file.Name(), ".json")
			decision, decided := readRunDecision(profile, device)
			if !decided {
				continue
			}
			commands := devices[device]
			commands.Name = cmp.Or(commands.Name, decision.Name)
			commands.Permission = "denied"
			if decision.Allowed {
				commands.Permission = "allowed"
			}
			devices[device] = commands
		}
		if len(devices) > 0 {
			result[entry.ID] = devices
		}
	}
	return result
}

// running returns the commands of a project by device.
func (l *lending) running(entry string) map[string]PeerCommands {
	l.mu.Lock()
	defer l.mu.Unlock()
	devices := make(map[string]PeerCommands)
	for _, run := range l.runs {
		if run.entry == entry && run.phase == runStarted {
			commands := devices[run.device]
			commands.Name = run.name
			commands.Running = append(commands.Running, PeerCommand{run.id, run.command, run.started})
			devices[run.device] = commands
		}
	}
	return devices
}

// allowRuns asks the person at this PC before the first command of a device.
// The page only opens the window. It cannot answer for them.
func (d *Desktop) allowRuns(projectID, deviceID string) error {
	if d.lent.asAdministrator() {
		return errors.New("Syncworking을 관리자 권한 없이 다시 시작한 뒤 허용하세요")
	}
	peer, ok := d.secretPeer(projectID, "", deviceID)
	if !ok {
		return errors.New("선택한 기기의 직접 LAN 연결을 확인하세요")
	}
	d.lent.mu.Lock()
	if d.lent.question != nil {
		d.lent.mu.Unlock()
		return errors.New("열려 있는 명령 실행 확인 창에 먼저 답하세요")
	}
	question := d.lent.open(peer.entry, deviceID)
	question.waiting++
	d.lent.mu.Unlock()
	go func() {
		select {
		case <-d.done:
			question.stop()
		case <-peer.session.done:
			question.stop()
		case <-question.answered:
		}
	}()
	refusal := d.decide(question, peer, runOffer{From: deviceID}, "", func() bool {
		current, ok := d.secretPeer(projectID, "", deviceID)
		return ok && current == peer
	})
	d.lent.mu.Lock()
	d.lent.close(question, refusal)
	d.lent.mu.Unlock()
	if refusal == refusedStopped || refusal == refusedFailed {
		return errors.New("명령 실행 허용을 저장하지 못했습니다. 기기 연결을 확인하고 다시 시도하세요")
	}
	return nil
}

// withdrawPeer forgets the permission of a device and ends its commands. It does
// not wait for those who hold the decisions, because a busy sync engine can take
// minutes to remove another member. It returns the other projects in which the
// same PC may still run commands.
func (d *Desktop) withdrawPeer(projectID, deviceID string) ([]string, error) {
	if !deviceIDPattern.MatchString(deviceID) {
		return nil, errors.New("명령 실행 허용을 해제할 기기를 확인하세요")
	}
	catalog, err := d.registry().Catalog()
	if err != nil {
		return nil, err
	}
	entries := lendingProjects(catalog)
	at := slices.IndexFunc(entries, func(entry projects.Entry) bool { return entry.ID == projectID })
	if at < 0 {
		return nil, errSyncStopped
	}
	decision, _ := readRunDecision(filepath.Dir(d.projectManifestDir(entries[at])), deviceID)
	if err := d.withdrawRuns(entries[at], deviceID); err != nil || decision.Nearby == "" {
		return nil, err
	}
	var others []string
	for _, entry := range entries {
		profile := filepath.Dir(d.projectManifestDir(entry))
		files, _ := os.ReadDir(runDecisions(profile))
		if slices.ContainsFunc(files, func(file os.DirEntry) bool {
			other, _ := readRunDecision(profile, strings.TrimSuffix(file.Name(), ".json"))
			return other.Allowed && other.Nearby == decision.Nearby
		}) {
			others = append(others, cmp.Or(entry.Label(), entry.ID))
		}
	}
	return others, nil
}
