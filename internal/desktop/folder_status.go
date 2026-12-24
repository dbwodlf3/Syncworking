package desktop

import (
	"cmp"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// engineFolder is the part of Syncthing's folder status that explains to the
// user what happens to the folder.
type engineFolder struct {
	State          string
	Error          string
	WatchError     string
	PullErrors     int
	NeedTotalItems int
	Sequence       int64
}

func (session *syncSession) folderStatuses() ([]FolderStatus, error) {
	var result []FolderStatus
	problems := make(map[string]FolderStatus)
	busy := false
	for _, folder := range session.project.Folders {
		status := FolderStatus{ID: folder.ID, Name: folder.Name}
		if reason := session.unavailable[folder.ID]; reason != "" {
			status.State, status.Error = "error", reason
			switch reason {
			case errFolderMissing.Error():
				status.State = "missing"
			case errFolderReplaced.Error():
				status.State = "unrecognized"
			}
			result = append(result, status)
			continue
		}
		if !busy {
			err := session.readFolderStatus(folder, &status)
			// The engine is up, but its database can take a while on the first scan.
			if busy = engineBusy(err); err != nil && !busy {
				return nil, err
			}
		}
		if status.State == "" {
			status.State = "scanning"
			// A busy engine has not settled what it reported before.
			if last, failed := session.folderProblems[folder.ID]; failed {
				status = last
			}
		}
		if status.Error != "" {
			problems[folder.ID] = status
		}
		result = append(result, status)
	}
	session.folderProblems = problems
	return result, nil
}

// stopped reports whether the folder does not sync until its problem is solved.
func (status FolderStatus) stopped() bool {
	return status.State == "error" || status.State == "missing" || status.State == "unrecognized"
}

func (session *syncSession) readFolderStatus(folder projects.Folder, status *FolderStatus) error {
	query := "?" + url.Values{"folder": {folder.ID}}.Encode()
	var stats engineFolder
	if err := session.api(http.MethodGet, "db/status"+query, nil, &stats); err != nil {
		return err
	}
	status.State, status.Remaining = stats.state(), stats.NeedTotalItems
	status.Error, status.sequence = stats.problem(), stats.Sequence
	if stats.WatchError != "" {
		status.Warning = "변경 사항을 바로 감지하지 못해 1시간마다 확인합니다: " + stats.WatchError
	}
	if status.Error == "" && stats.PullErrors > 0 {
		var failed struct{ Errors []pullFailure }
		if err := session.api(http.MethodGet, "folder/errors"+query+"&perpage=500", nil, &failed); err == nil {
			status.Error = pullProblem(failed.Errors, stats.PullErrors)
		}
	}
	return nil
}

// The missing marker can be the only trace of missing files. Whoever puts it back
// has them deleted on every PC, and choosing the folder again brings them back.
var errFolderUnmarked = errors.New("폴더의 .stfolder 표시가 사라져 동기화를 멈췄습니다. ‘폴더 위치 지정’에서 이 폴더를 다시 선택하면 다른 기기의 파일과 처음부터 비교합니다")

const diskFull = "디스크 공간이 부족해 파일을 받지 못했습니다. 공간을 확보하세요"

// pullFailure is an item that the engine could not receive, and why.
type pullFailure struct{ Path, Error string }

func (failure pullFailure) has(reasons ...string) bool {
	return slices.ContainsFunc(reasons, func(reason string) bool { return strings.Contains(failure.Error, reason) })
}

// passes reports a failure that ends without anybody's help: the device that
// delivers the item ("pull: ") left or saved it again, or something changed here
// and is scanned first.
func (failure pullFailure) passes() bool {
	return failure.cause() != unreadable &&
		failure.has("no connected device has the required version", "pull: ", "modified but not rescanned", "scheduling scan")
}

// The causes come in the order in which the page names them. One that can stay
// for long must not hide what is settled soon.
type pullCause int

const (
	fullDisk   pullCause = iota
	unready              // Open in another program, or anything else that has to be looked up here.
	unreadable           // The same on the PC that delivers the file.
	keptFolder           // Deleted elsewhere, but it still holds files that are not shared.
	invalidName
)

func (failure pullFailure) cause() pullCause {
	switch {
	case failure.has("insufficient space", "not enough space", "no space left"):
		return fullDisk
	case failure.has("pull: generic error"):
		return unreadable
	case failure.has("directory has been deleted on a remote device"):
		return keptFolder
	case failure.has("name is invalid"):
		return invalidName
	}
	return unready
}

// pullProblem explains the failures that somebody has to settle, one cause after
// the other. The engine lists only the first of very many.
func pullProblem(listed []pullFailure, total int) string {
	others := total - len(listed)
	listed = slices.DeleteFunc(listed, pullFailure.passes)
	if len(listed) == 0 {
		return ""
	}
	first := slices.MinFunc(listed, func(a, b pullFailure) int { return cmp.Compare(a.cause(), b.cause()) })
	alike := slices.DeleteFunc(slices.Clone(listed), func(failure pullFailure) bool { return failure.cause() != first.cause() })
	count := len(alike)
	if count == len(listed) {
		count += max(others, 0)
	}
	switch first.cause() {
	case fullDisk:
		return diskFull
	case unreadable:
		return fmt.Sprintf("보내는 PC에서 읽지 못해 파일 %d개를 받지 못했습니다. 그 PC의 다른 프로그램에서 열려 있는지 확인하세요: %s", count, first.Path)
	case keptFolder:
		return "다른 PC에서 지우거나 옮긴 폴더가 이 PC에 남아 있습니다. 공유하지 않는 파일이 들어 있기 때문입니다. 필요 없으면 폴더를 직접 지우세요: " + first.Path
	case invalidName:
		return fmt.Sprintf("Windows에서 쓸 수 없는 이름이라 파일 %d개를 받지 못했습니다. 파일을 만든 PC에서 이름을 바꾸세요: %s", count, first.Path)
	}
	return fmt.Sprintf("파일 %d개를 받지 못했습니다. 다른 프로그램에서 열려 있는지 확인하세요: %s", count, first.Path)
}

// state reduces the engine's internal steps to the ones the page explains.
func (stats engineFolder) state() string {
	switch stats.State {
	case "idle", "cleaning", "clean-waiting":
		return "idle"
	case "syncing", "sync-waiting", "sync-preparing":
		return "syncing"
	case "error":
		if stats.unmarked() {
			return "unrecognized"
		}
		return "error"
	default:
		return "scanning"
	}
}

func (stats engineFolder) unmarked() bool { return strings.Contains(stats.Error, "marker missing") }

func (stats engineFolder) problem() string {
	switch {
	case strings.Contains(stats.Error, "path missing"), strings.Contains(stats.Error, "not a directory"):
		return errFolderMissing.Error()
	case stats.unmarked():
		return errFolderUnmarked.Error()
	case strings.Contains(stats.Error, "insufficient space"):
		return diskFull
	case stats.Error != "":
		return "폴더를 동기화하지 못했습니다: " + stats.Error
	}
	return ""
}
