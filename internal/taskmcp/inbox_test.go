package taskmcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
)

func TestInboxUsesOneBoundRequestAndKeepsLegacyCursor(t *testing.T) {
	const folder = "/projects/project/folders/notes"
	q := agentapi.TaskQuestion{QuestionMessage: agentapi.QuestionMessage{ID: "question", TaskID: "task", TaskRevision: 3}}
	job := handoff.Summary{ID: "job", LocalWorker: true, Status: "requested"}
	var requests atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+folder+"/inbox", func(w http.ResponseWriter, r *http.Request) {
		inbox := agentapi.WorkInbox{}
		inbox.AddQuestion("question", q)
		inbox.AddHandoff(job)
		json.NewEncoder(w).Encode(inbox)
	})
	mux.HandleFunc("POST "+folder+"/handoffs/list_handoffs", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(handoff.List{Handoffs: []handoff.Summary{job}})
	})
	mux.HandleFunc("POST "+folder+"/task-questions/list_task_questions", func(w http.ResponseWriter, r *http.Request) {
		var in agentapi.QuestionFilter
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			t.Error(err)
		}
		out := agentapi.TaskQuestions{}
		if in.Inbox {
			out.Questions = append(out.Questions, q)
		}
		json.NewEncoder(w).Encode(out)
	})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("workspace") == "" || r.Header.Get("Authorization") != "Bearer fixture" {
			t.Error("unbound inbox request")
		}
		requests.Add(1)
		mux.ServeHTTP(w, r)
	}))
	defer server.Close()
	c := connection{client: server.Client(), base: server.URL, workspace: t.TempDir(), folderPath: folder, token: "fixture", folderInbox: true}
	view, err := c.inbox(t.Context())
	if err != nil || len(view.Notices) != 2 || requests.Swap(0) != 1 {
		t.Fatal("combined inbox", view, err)
	}
	c.folderInbox = false
	legacy, err := c.inbox(t.Context())
	if err != nil || legacy.Cursor != view.Cursor || requests.Load() != 3 {
		t.Fatal("legacy inbox", legacy, err)
	}
}
