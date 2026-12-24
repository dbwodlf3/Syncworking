package agentapi

import (
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

func TestInboxNamesWorkThatNeedsAnAgent(t *testing.T) {
	for name, tc := range map[string]struct {
		job             handoff.Summary
		noticed, manual bool
	}{
		"assigned":           {handoff.Summary{LocalWorker: true, Status: "requested", State: "requested"}, true, true},
		"assigned, finished": {handoff.Summary{LocalWorker: true, Status: "completed", State: "completed", Revision: 2}, false, false},
		"withdrawn work":     {handoff.Summary{LocalWorker: true, Status: "declined", State: "cancelled", Revision: 2}, true, false},
		"automatic service":  {handoff.Summary{LocalWorker: true, Service: handoff.Verify, Status: "requested", State: "requested"}, false, false},
		"not answered yet":   {handoff.Summary{LocalRequester: true, Status: "requested", State: "requested"}, false, false},
		"files in transit":   {handoff.Summary{LocalRequester: true, Status: "issue", State: "waiting", Revision: 1}, false, false},
		"files replaced":     {handoff.Summary{LocalRequester: true, Status: "issue", State: "waiting", Revision: 1, InputsChanged: true}, true, false},
		"failed run":         {handoff.Summary{LocalRequester: true, Status: "declined", State: "failed", Revision: 3}, true, false},
		"older local API":    {handoff.Summary{LocalRequester: true, Status: "issue", Revision: 1}, true, false},
	} {
		var inbox WorkInbox
		inbox.AddHandoff(tc.job)
		if (len(inbox.Notices) == 1) != tc.noticed || inbox.ManualHandoff != tc.manual || (tc.noticed && inbox.Notices[0].State != tc.job.State) {
			t.Errorf("%s: %+v", name, inbox)
		}
	}
}

func TestAnswerNoticeNamesTheTaskRevision(t *testing.T) {
	check := QuestionMessage{TaskRevision: 3}
	for name, tc := range map[string]struct {
		question TaskQuestion
		revision uint64
	}{
		"open check":     {TaskQuestion{QuestionMessage: check}, 3},
		"answered check": {TaskQuestion{check, &TaskAnswer{TaskRevision: 4}}, 3},
		"status":         {TaskQuestion{Answer: &TaskAnswer{TaskRevision: 4}}, 4},
	} {
		var inbox WorkInbox
		inbox.AddQuestion("answer", tc.question)
		if got := inbox.Notices[0].Revision; got != tc.revision {
			t.Errorf("%s: revision %d", name, got)
		}
	}
}
