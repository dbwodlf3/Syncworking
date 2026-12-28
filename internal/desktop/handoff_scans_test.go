package desktop

import (
	"fmt"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"
)

func TestHandoffScansBatchByFolder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		got := make(map[string][]string)
		session := scriptedEngine(func(endpoint string, r *http.Request) any {
			q := r.URL.Query()
			folder := q.Get("folder")
			if r.Method != http.MethodPost || endpoint != "db/scan" || len(q["sub"]) == 0 || got[folder] != nil {
				t.Errorf("unexpected request %s %s", r.Method, r.URL)
			}
			if elapsed := time.Since(start); elapsed != handoffScanDelay {
				t.Errorf("flushed after %v", elapsed)
			}
			got[folder] = q["sub"]
			slices.Sort(got[folder])
			return nil
		}).session()
		for range 100 {
			session.scanHandoff("a", "handoffs/one")
		}
		session.scanHandoff("b", "handoffs/one")
		time.Sleep(handoffScanDelay - time.Millisecond)
		if len(got) != 0 {
			t.Fatal("flushed before the end of the batch")
		}
		session.scanHandoff("a", "한 글 & +.txt")
		time.Sleep(time.Millisecond)
		synctest.Wait()
		if len(got) != 2 || !slices.Equal(got["a"], []string{"handoffs/one", "한 글 & +.txt"}) ||
			!slices.Equal(got["b"], []string{"handoffs/one"}) {
			t.Fatalf("unexpected batches: %v", got)
		}
		if session.handoffScans.running || len(session.handoffScans.pending) != 0 {
			t.Fatal("scanner stayed active after flushing")
		}
	})
}

func TestHandoffScansDuringFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var batches [][]string
		started, resume := make(chan struct{}), make(chan struct{})
		session := scriptedEngine(func(_ string, r *http.Request) any {
			batches = append(batches, r.URL.Query()["sub"])
			if len(batches) == 1 {
				close(started)
				<-resume
			}
			return nil
		}).session()
		session.scanHandoff("a", "first")
		<-started
		session.scanHandoff("a", "first") // Saved again after the request was sent.
		for i := range maxHandoffScans + 20 {
			session.scanHandoff("a", fmt.Sprint(i))
		}
		time.Sleep(2 * handoffScanDelay)
		if len(batches) != 1 {
			t.Fatal("two concurrent scans")
		}
		close(resume)
		time.Sleep(2 * handoffScanDelay)
		synctest.Wait()
		if len(batches) != 2 || len(batches[1]) != maxHandoffScans || !slices.Contains(batches[1], "first") {
			t.Fatalf("unexpected follow-up batch: %v", batches)
		}
		session.scanHandoff("a", "last")
		close(session.done)
		synctest.Wait()
		if len(batches) != 2 || session.handoffScans.running || len(session.handoffScans.pending) != 0 {
			t.Fatal("did not stop cleanly during the batch window")
		}
	})
}
