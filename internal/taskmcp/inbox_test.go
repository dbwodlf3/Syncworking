package taskmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

func BenchmarkUnchangedInbox(b *testing.B) {
	var c connection
	notices := make([]agentapi.WorkNotice, 500)
	for i := range notices {
		notices[i] = agentapi.WorkNotice{Kind: "answer", ID: fmt.Sprintf("%032x", i)}
	}
	c.unseen("", "cursor", notices)
	b.ReportAllocs()
	for b.Loop() {
		if got := c.unseen("cursor", "cursor", notices); got == nil || len(got) != 0 {
			b.Fatal("unchanged inbox returned news")
		}
	}
}

func BenchmarkOneChangedNotice(b *testing.B) {
	var c connection
	before, after := make([]agentapi.WorkNotice, 500), make([]agentapi.WorkNotice, 500)
	for i := range before {
		before[i] = agentapi.WorkNotice{Kind: "handoff", ID: fmt.Sprintf("%032x", i), AppStep: &handoff.AppStepSummary{Sequence: 2}}
		after[i] = before[i]
		after[i].AppStep = &handoff.AppStepSummary{Sequence: 2}
	}
	after[250].AppStep.Sequence++
	c.unseen("", "before", before)
	b.ReportAllocs()
	for b.Loop() {
		if got := c.unseen("before", "after", after); len(got) != 1 || got[0].ID != after[250].ID {
			b.Fatal("did not isolate the one changed step")
		}
	}
}

func TestUnseenMatchesAfterInsertionsAndRemovals(t *testing.T) {
	var c connection
	before := []agentapi.WorkNotice{
		{Kind: "answer", ID: "a"}, {Kind: "handoff", ID: "a", Role: "worker"},
		{Kind: "handoff", ID: "c", AppStep: &handoff.AppStepSummary{Sequence: 1}},
		{Kind: "handoff", ID: "d"},
		{Kind: "handoff", ID: "e", AppStep: &handoff.AppStepSummary{Sequence: 1}},
		{Kind: "question", ID: "a"},
	}
	after := []agentapi.WorkNotice{
		{Kind: "handoff", ID: "a", Role: "worker", Revision: 2},
		{Kind: "handoff", ID: "b"},
		{Kind: "handoff", ID: "c", AppStep: &handoff.AppStepSummary{Sequence: 1}},
		{Kind: "handoff", ID: "d", AppStep: &handoff.AppStepSummary{Sequence: 1}},
		{Kind: "handoff", ID: "e", AppStep: &handoff.AppStepSummary{Sequence: 2}},
		{Kind: "question", ID: "a"},
	}
	c.unseen("", "before", before)
	got := c.unseen("before", "after", after)
	if len(got) != 3 || got[0].ID != "b" || got[1].ID != "d" || got[2].ID != "e" {
		t.Fatalf("new notices: %+v", got)
	}
}

func TestWaitReturnsOnlyNews(t *testing.T) {
	var question, answer agentapi.TaskQuestion
	question.ID, answer.ID, answer.Answer = "question", "old answer", &agentapi.TaskAnswer{Text: "Done"}
	job := handoff.Summary{ID: "job", LocalWorker: true, Status: "requested"}
	state, inbox := t.TempDir(), agentapi.WorkInbox{}
	routes := http.NewServeMux()
	routes.HandleFunc("GET "+testFolder+"/inbox", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(inbox)
	})
	startApp(t, state, routes)
	c := testConnection(t, state, agentapi.TaskTokenFile)
	wait := func(c *connection, cursor string) inboxView {
		t.Helper()
		_, view, err := c.waitForWork(t.Context(), nil, waitInput{Cursor: cursor, TimeoutSeconds: new(int)})
		if err != nil || view.Changed != (len(view.Notices) > 0) {
			t.Fatal(view, err)
		}
		return view
	}
	inbox.AddQuestion("answer", answer)
	first := wait(c, "")
	if len(first.Notices) != 1 {
		t.Fatal("missing the notices from before this session", first)
	}
	inbox.AddQuestion("question", question)
	inbox.AddHandoff(job)
	second := wait(c, first.Cursor)
	if len(second.Notices) != 2 || second.Notices[0].Kind != "handoff" || second.Notices[0].Role != "worker" || second.Notices[1].ID != "question" {
		t.Fatal("expected only the new notices", second)
	}
	if other := wait(testConnection(t, state, agentapi.TaskTokenFile), second.Cursor); other.Changed || other.Cursor != second.Cursor {
		t.Fatal("another session does not know an unchanged cursor", other)
	}
	// This agent answers the question and accepts the handoff.
	inbox = agentapi.WorkInbox{}
	inbox.AddQuestion("answer", answer)
	job.Status, job.Revision = "issue", 1
	inbox.AddHandoff(job)
	third := wait(c, second.Cursor)
	if third.Changed || third.Cursor == second.Cursor {
		t.Fatal("woken by its own reports", third)
	}
	inbox = agentapi.WorkInbox{}
	job.ReplyRevision = 1
	inbox.AddHandoff(job)
	for _, cursor := range []string{second.Cursor, third.Cursor} {
		if reply := wait(c, cursor); len(reply.Notices) != 1 || reply.Notices[0].ReplyRevision != 1 || reply.Notices[0].Status != "issue" {
			t.Fatal("missed the requester's reply", reply)
		}
	}
}
