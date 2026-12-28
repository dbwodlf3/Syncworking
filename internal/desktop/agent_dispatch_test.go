package desktop

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbwodlf3/Syncworking/internal/agentapi"
	"github.com/dbwodlf3/Syncworking/internal/manifest"
)

func TestReceiverSharesOneListingAcrossFolders(t *testing.T) {
	d := testDesktop(t)
	entry := saveTestProject(t, d, t.TempDir(), t.TempDir())
	writer, err := manifest.WriterID(d.projectManifestDir(entry))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for i, folder := range entry.Project.Folders {
		task := AgentTask{ID: strings.Repeat(strconv.Itoa(i), 32), ProjectID: entry.ID, FolderID: folder.ID,
			taskStart: taskStart{Agent: "Tester", Title: "Status", Scope: "."}, Writer: writer,
			taskUpdate: taskUpdate{Revision: 1, Status: []string{"working", "completed"}[i]}, CreatedAt: now, UpdatedAt: now}
		storeTask(t, d, entry, task)
		if _, err := d.askTask(entry, folder.ID, agentapi.AskTask{TaskID: task.ID, Kind: "status"}); err != nil {
			t.Fatal(err)
		}
	}
	r := &folderReceiver{desktop: d, secret: "fixture"}
	work, err := r.collect(t.Context())
	if err != nil || len(work) != 2 {
		t.Fatalf("expected one question per folder: %v, %v", work, err)
	}
	for i, item := range work {
		if !strings.HasPrefix(item.id, entry.ID+"/"+entry.Project.Folders[i].ID+"/") {
			t.Fatal("question reached the wrong folder", item.id)
		}
		if err := item.run(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if next, err := r.collect(t.Context()); err != nil || len(next) != 0 {
		t.Fatalf("answered questions returned on the next pass: %v, %v", next, err)
	}
}

func TestReceiverShutdownWithAllLanesBusy(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := &folderReceiver{desktop: &Desktop{}}
		lanes := []receiverLane{checkLane, verifyLane, modelLane, programLane, appLane}
		for range 8 {
			lanes = append(lanes, sessionLane)
		}
		started := make(chan struct{}, len(lanes))
		finish := make(chan struct{})
		collect := func(context.Context) ([]incomingWork, error) {
			var work []incomingWork
			for i, lane := range lanes {
				work = append(work, incomingWork{id: strconv.Itoa(i), lane: lane, run: func(context.Context) error {
					started <- struct{}{}
					<-finish
					return nil
				}})
			}
			return work, nil
		}
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			r.dispatch(ctx, collect)
		}()
		synctest.Wait()
		if len(started) != len(lanes) {
			t.Errorf("started %d of %d concurrent jobs", len(started), len(lanes))
		}
		cancel()
		synctest.Wait() // The receiver is no longer collecting results.
		close(finish)
		synctest.Wait()
		select {
		case <-stopped:
		default:
			t.Fatal("completed workers blocked shutdown")
		}
		if r.desktop.receiving.inUse() {
			t.Fatal("left the update gate occupied")
		}
	})
}

func TestReceiverQueuesAndSlowCollection(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		r := &folderReceiver{desktop: &Desktop{}}
		started := make(chan string, 16)
		resume := make(chan struct{})
		firstDone := make(chan struct{})
		passes := 0
		job := func(id string, lane receiverLane) incomingWork {
			return incomingWork{id: id, lane: lane, run: func(context.Context) error {
				started <- id
				if id == "one" {
					<-resume
				}
				return nil
			}}
		}
		collect := func(context.Context) ([]incomingWork, error) {
			passes++
			if passes != 1 {
				return nil, nil
			}
			time.Sleep(2 * receiverInterval) // Slower than a tick on a busy PC.
			close(firstDone)
			return []incomingWork{job("one", programLane), job("two", programLane), job("two", programLane), job("check", checkLane)}, nil
		}
		go r.dispatch(ctx, collect)
		<-firstDone
		synctest.Wait()
		if passes != 1 || len(started) != 2 {
			t.Fatalf("unexpected overlap or extra pass: %d passes, %d jobs", passes, len(started))
		}
		first, other := <-started, <-started
		if first != "one" && other != "one" || first != "check" && other != "check" {
			t.Fatal("a different lane had to wait for the program", first, other)
		}
		close(resume)
		synctest.Wait()
		if len(started) != 1 || <-started != "two" {
			t.Fatal("did not run the next request exactly once")
		}
		time.Sleep(receiverInterval)
		synctest.Wait()
		if passes != 2 || r.desktop.receiving.inUse() {
			t.Fatal("did not resume normal checks after the slow pass", passes)
		}
	})
}
