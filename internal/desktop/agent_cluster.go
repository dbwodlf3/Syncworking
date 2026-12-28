package desktop

import (
	"cmp"
	"context"
	"net/http"
	"path/filepath"
	"slices"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/handoff"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
	"github.com/dbwodlf3/Syncworking/internal/projects"
)

// ProjectCluster is read only while the board is open. Unlike ordinary task
// polling it asks the sync engine about live connections, once per project.
func (d *Desktop) ProjectCluster(id string) (agentapi.Cluster, error) {
	entry, err := d.registry().Read(id)
	if err != nil {
		return agentapi.Cluster{}, err
	}
	return d.cluster(context.Background(), entry, "")
}

func (d *Desktop) agentCluster(w http.ResponseWriter, r *http.Request) {
	entry, _, ok := d.taskRequestTarget(w, r)
	if !ok {
		return
	}
	var page agentapi.ListPage
	if !decodeAgentBody(w, r, manifest.MaxRecordBytes, &page) {
		writeAgentError(w, http.StatusBadRequest, "invalid_list_range")
		return
	}
	board, err := d.cluster(r.Context(), entry, r.PathValue("folder"))
	if err != nil {
		writeAgentError(w, http.StatusInternalServerError, "cluster_unavailable")
		return
	}
	if board.Work, board.ListRange, ok = agentapi.Page(board.Work, page); !ok {
		writeAgentError(w, http.StatusBadRequest, "invalid_list_range")
		return
	}
	writeAgentJSON(w, http.StatusOK, board)
}

func (d *Desktop) cluster(ctx context.Context, entry projects.Entry, folderID string) (agentapi.Cluster, error) {
	now := time.Now().UTC()
	board := agentapi.Cluster{CheckedAt: now, Workers: []agentapi.ClusterWorker{}, Work: []agentapi.ClusterWork{}}
	dir := d.projectManifestDir(entry)
	writer, err := manifest.LocalWriterID(dir)
	if err != nil {
		return board, err
	}
	work, err := d.listWork(entry)
	if err != nil {
		return board, err
	}
	tasks, err := work.tasks("working", folderID)
	if err != nil {
		return board, err
	}
	questions, err := work.taskQuestions(tasks)
	if err != nil {
		return board, err
	}
	asked := map[string]bool{}
	for _, q := range questions {
		if !q.Automatic && needsOwnerAnswer(q.TaskQuestion, q.task) {
			asked[q.TaskID] = true
		}
	}
	for _, task := range tasks {
		row := clusterTask(task, entry, writer, asked[task.ID], now)
		row.Decision = decisionOf(dir, task)
		row.CanKeepSolo = row.Local && task.PrivateEdit && !task.Provisional && !task.InUnsharedWorktree && row.Decision != "solo"
		board.Work = append(board.Work, row)
	}
	board.Counts.Tasks = len(tasks)
	var connected map[string]bool
	if engine := d.projectEngine(entry.ID); engine != nil {
		connected, _ = engine.connectedWorkerDevices(entry.Project.ID, dir)
	}
	board.ConnectionsKnown = connected != nil
	for _, folder := range entry.Project.Folders {
		if folderID != "" && folder.ID != folderID {
			continue
		}
		settings, _ := d.readSessionSettings(entry.ID, folder.ID)
		board.Policies = append(board.Policies, agentapi.SessionPolicy{FolderID: folder.ID, Auto: settings.Auto, Limit: settings.Limit, Helpers: settings.Helpers})
		catalog := handoff.OpenCatalog(dir, folder.ID)
		catalog.Entries = work.files
		jobs, err := catalog.List(ctx, handoff.Filter{})
		if err != nil {
			return board, err
		}
		workers, err := catalog.OffersFor(jobs, handoff.WorkerFilter{}, connected)
		if err != nil {
			return board, err
		}
		for _, offer := range workers.Workers {
			state := offer.Readiness(connected)
			// Retired sessions accumulate indefinitely. Keep recent withdrawals
			// visible for a day. Any outstanding request stays on the board.
			if (state == "stale" || state == "unavailable") && now.Sub(offer.UpdatedAt) > 24*time.Hour {
				continue
			}
			if !filepath.IsAbs(folder.Path) && state == "ready" {
				state = "unavailable" // This PC has no copy of the folder.
			}
			if offer.Service == handoff.ModelSession {
				if state == "ready" || state == "local" {
					board.Counts.ReadyAccounts++
				}
			} else if state == "ready" {
				if offer.Service == "" {
					board.Counts.ReadyAgents++
				} else {
					board.Counts.ReadyServices++
				}
			}
			resources := offer.CurrentResources()
			board.Workers = append(board.Workers, agentapi.ClusterWorker{
				ID: offer.ID, FolderID: folder.ID, Agent: offer.Agent, Profile: offer.Profile,
				Device: offer.Device, DeviceID: offer.DeviceID, Service: offer.Service, Tags: offer.Tags,
				Capabilities: offer.Capabilities, Local: offer.Local, Readiness: state, PendingJobs: offer.PendingJobs,
				UpdatedAt: offer.UpdatedAt, Resources: resources, ShortOf: resources.Short(), Seat: offer.Seat,
			})
		}
		for _, job := range jobs.Handoffs {
			if filepath.IsAbs(folder.Path) {
				catalog.CheckInputs(folder.Path, &job)
			}
			item := clusterJob(job, folder.ID)
			if job.Session != nil && (!finishedHandoff(job) || now.Sub(job.UpdatedAt) < 24*time.Hour) {
				board.Sessions = append(board.Sessions, item)
			}
			if !finishedHandoff(job) || (item.Action != "" && now.Sub(job.UpdatedAt) < 24*time.Hour) {
				board.Work = append(board.Work, item)
				board.Counts.Handoffs++
			}
		}
	}
	slices.SortStableFunc(board.Work, func(a, b agentapi.ClusterWork) int {
		return cmp.Or(openFirst(a.Action == "", b.Action == ""), b.UpdatedAt.Compare(a.UpdatedAt))
	})
	slices.SortStableFunc(board.Workers, func(a, b agentapi.ClusterWorker) int {
		return cmp.Or(openFirst(a.Readiness != "ready", b.Readiness != "ready"), cmp.Compare(a.Device, b.Device), cmp.Compare(a.Service, b.Service), cmp.Compare(a.Agent, b.Agent))
	})
	board.Total = len(board.Work)
	for _, item := range board.Work {
		if item.Action != "" {
			board.Counts.NeedsAction++
		}
	}
	return board, nil
}

func clusterTask(task AgentTask, entry projects.Entry, writer string, asked bool, now time.Time) agentapi.ClusterWork {
	item := agentapi.ClusterWork{
		Kind: "task", ID: task.ID, FolderID: task.FolderID, Title: task.Title, Agent: task.Agent, Profile: task.Profile,
		Device: task.Device, Local: task.Writer == writer, State: task.Status, Provisional: task.Provisional,
		Note: task.Note, Revision: task.Revision, UpdatedAt: task.UpdatedAt,
	}
	if task.Checkpoint != nil {
		item.NextStep = task.Checkpoint.NextStep
	}
	report := task.report(now)
	switch {
	case asked:
		item.State = "question"
		if item.Local {
			item.Action = "answer_task_question"
		}
	case report.NeedsConfirmation && item.Local && !task.placeholder() && now.Sub(task.UpdatedAt) >= 24*time.Hour:
		item.State, item.Action = "unconfirmed", "confirm_task"
	case canClose(entry, writer, report) && now.Sub(task.UpdatedAt) >= 7*24*time.Hour:
		item.State, item.Action = "unconfirmed", "review_task"
	case task.AwaitingReport:
		item.State = "awaiting_report"
	case report.NeedsConfirmation:
		item.State = "unconfirmed"
	}
	return item
}

func clusterJob(j handoff.Summary, folder string) agentapi.ClusterWork {
	item := agentapi.ClusterWork{
		Kind: "handoff", ID: j.ID, FolderID: folder, Title: j.Title, Agent: j.Agent, Profile: j.Profile,
		Device: j.Device, Local: j.LocalRequester, WorkerID: j.WorkerID, WorkerAgent: j.WorkerAgent,
		WorkerProfile: j.WorkerProfile, WorkerDevice: j.WorkerDevice, LocalWorker: j.LocalWorker, Service: j.Service,
		State: j.State, Code: j.Code, Params: j.Params, Note: j.Note, Revision: j.Revision,
		ReplyRevision: j.ReplyRevision, UpdatedAt: j.UpdatedAt, Replied: j.Replied,
	}
	if j.Session != nil && len(j.OutputPaths) == 1 {
		item.Session, item.Output, item.Delivered = j.Session, j.OutputPaths[0], j.Delivery != nil
	}
	switch {
	case j.LocalWorker && j.Service == "" && (j.State == "requested" || (j.State == "issue" && j.Replied)):
		item.Action = "review_request"
	case j.LocalRequester && j.InputsChanged:
		item.Action = "check_inputs"
	case j.LocalRequester && j.State == "issue" && !j.Replied && j.Code == "":
		item.Action = "reply_handoff"
	case j.LocalWorker && j.State == "issue" && j.Code != "":
		item.Action = "check_worker"
	case j.LocalRequester && j.State == "completed" && len(j.OutputPaths) > 0 && j.Delivery == nil:
		item.Action = "verify_outputs"
	case j.LocalRequester && slices.Contains([]string{"failed", "interrupted", "declined", "timed-out"}, j.State):
		item.Action = "review_failure"
	}
	return item
}
