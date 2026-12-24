package desktop

import (
	"slices"
	"strings"
	"sync"
)

// receiverGate keeps a restart and the receiver's long work apart. A program,
// an app session or a review for another PC is lost when the app closes. Checks
// are short and start again afterwards, so they always pass.
type receiverGate struct {
	mu      sync.Mutex
	running int
	closed  bool // A restart is due, so nothing new may delay it.
}

func (lane receiverLane) repeatable() bool { return lane == checkLane || lane == verifyLane }

func (g *receiverGate) enter(lane receiverLane) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	if lane.repeatable() {
		return true
	}
	if g.closed {
		return false
	}
	g.running++
	return true
}

func (g *receiverGate) leave(lane receiverLane) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !lane.repeatable() {
		g.running--
	}
}

func (g *receiverGate) setClosed(closed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = closed
}

func (g *receiverGate) isClosed() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.closed
}

func (g *receiverGate) inUse() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.running > 0
}

// interruptionTexts tells the person what a restart would cut short.
var interruptionTexts = map[string]string{
	"work":      "다른 PC가 맡긴 작업을 이 PC에서 실행하고 있습니다. 지금 재시작하면 작업이 중단됩니다",
	"viewer":    "이 PC에서 연 원격 화면이 있습니다. 지금 재시작하면 원격 화면이 닫힙니다",
	"setup":     "프로그램을 설치하거나 설정하고 있습니다. 지금 재시작하면 완료되지 않을 수 있습니다",
	"git":       "Git 커밋을 가져오거나 보내고 있습니다. 지금 재시작하면 중단됩니다",
	"commands":  "다른 PC에 맡기거나 다른 PC가 맡긴 명령이 끝나지 않았거나 결과가 아직 전달되지 않았습니다. 지금 재시작하면 명령이 중단되거나 결과를 잃을 수 있습니다",
	"admission": "참여나 값 전송 승인을 기다리고 있습니다. 지금 재시작하면 취소됩니다",
	"reconnect": "프로젝트를 초대한 PC에 연결하는 중입니다. 지금 재시작하면 취소됩니다",
	"input":     "저장하지 않은 입력 내용이 있습니다. 지금 재시작하면 사라집니다",
}

type interruptions []string

func (reasons interruptions) first() string {
	if len(reasons) == 0 {
		return ""
	}
	return reasons[0]
}

func (reasons interruptions) describe() string {
	var lines []string
	for _, reason := range reasons {
		lines = append(lines, interruptionTexts[reason])
	}
	return strings.Join(lines, "\n")
}

// lasting reports whether something can hold up a restart for hours: a command
// such as a build, or something that only a person ends. Others can use this PC
// meanwhile.
func (reasons interruptions) lasting() bool {
	return slices.ContainsFunc(reasons, func(reason string) bool {
		return slices.Contains([]string{"viewer", "commands", "reconnect", "input"}, reason)
	})
}

// interruptions names what a restart would cut short.
func (d *Desktop) interruptions() interruptions {
	viewing, admitting, reconnecting := false, held(&d.secretMu), false
	for _, ws := range d.snapshot() {
		ws.mu.Lock()
		viewing = viewing || len(ws.viewers) > 0
		approved := ws.reconnect != nil && ws.reconnect.approved
		admitting = admitting || ws.waiting != nil || ws.reconnect != nil && !approved || ws.invite.busy()
		reconnecting = reconnecting || approved
		ws.mu.Unlock()
	}
	var reasons interruptions
	for _, each := range []struct {
		reason  string
		applies bool
	}{
		// What lasts comes first, and before that what only a person here ends.
		// Others use this PC meanwhile, so the end of their work would not bring
		// the restart closer.
		{"viewer", viewing}, {"reconnect", reconnecting}, {"input", d.unsavedInput.Load()}, {"commands", d.peerRunsActive()},
		{"work", d.receiving.inUse()}, {"setup", held(&d.installMu)}, {"git", d.gitOperations.Running()}, {"admission", admitting},
	} {
		if each.applies {
			reasons = append(reasons, each.reason)
		}
	}
	return reasons
}

func held(mu *sync.Mutex) bool {
	if mu.TryLock() {
		mu.Unlock()
		return false
	}
	return true
}
