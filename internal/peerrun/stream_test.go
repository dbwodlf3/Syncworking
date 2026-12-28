package peerrun

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

func TestLargeOutputStaysWithinFrameLimit(t *testing.T) {
	var wire bytes.Buffer
	sender := NewSender(func(line []byte) error {
		_, err := wire.Write(line)
		return err
	}, Cmd)
	// A single write may grow several times over when escaped for JSON.
	input := strings.Repeat("한글\t<&>🙂\n", 50000)
	if _, err := io.WriteString(sender, input); err != nil {
		t.Fatal(err)
	}
	if err := sender.Finish(Frame{Results: &Results{}}); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	err := Receive(&wire, func() {}, func(f Frame) { got.WriteString(f.Output) })
	if err != nil || got.String() != input {
		t.Fatalf("received %d of %d bytes: %v", got.Len(), len(input), err)
	}
}

func TestStreamCarriesOutputInOrder(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		reader, writer := io.Pipe()
		sender := NewSender(func(line []byte) error { _, err := writer.Write(line); return err }, PowerShell)
		done := make(chan struct{})
		var running sync.WaitGroup
		running.Go(func() {
			if err := sender.Keep(done); err != nil {
				t.Error(err)
			}
		})
		running.Go(func() {
			_ = sender.Send(Frame{Waiting: WaitFiles, Missing: 3})
			_ = sender.Send(Frame{Started: &Started{MemoryLimitMiB: 512}})
			_, _ = sender.Write([]byte("첫 줄\nContinue? "))
			time.Sleep(12 * time.Second)
			_, _ = sender.Write([]byte("yes\n" + strings.Repeat("0123456789\n", 20000) + "\xed\x95"))
			_, _ = sender.Write([]byte("\x9c"))
			_ = sender.Finish(Frame{Ended: &Ending{Code: 7}})
			time.Sleep(KeepAlive) // Until the results are known.
			close(done)
			_ = sender.Send(Frame{Results: &Results{Sequence: 9}})
			writer.Close()
		})
		var output strings.Builder
		var frames []Frame
		extended, empty := 0, 0
		start := time.Now()
		var question time.Duration
		err := Receive(reader, func() { extended++ }, func(f Frame) {
			output.WriteString(f.Output)
			if question == 0 && strings.HasSuffix(output.String(), "Continue? ") {
				question = time.Since(start)
			}
			if reflect.ValueOf(f).IsZero() {
				empty++
			} else if f.Output == "" {
				frames = append(frames, f)
			} else if len(f.Output) > 64<<10 && !strings.HasPrefix(f.Output, "yes") {
				t.Errorf("%d bytes in one frame", len(f.Output))
			}
		})
		running.Wait()
		if err != nil || len(frames) != 4 || frames[0].Missing != 3 || frames[1].Started.MemoryLimitMiB != 512 || frames[2].Ended.Code != 7 || frames[3].Results.Sequence != 9 {
			t.Fatal(frames, err)
		}
		if want := "첫 줄\nContinue? yes\n" + strings.Repeat("0123456789\n", 20000) + "한"; output.String() != want {
			t.Fatalf("%d bytes of output, want %d", output.Len(), len(want))
		}
		if question == 0 || question > time.Second {
			t.Errorf("the question arrived after %v", question)
		}
		if empty != 3 || extended < 6 {
			t.Errorf("%d signs of life in 17 seconds, %d reads", empty, extended)
		}
	})
}

func TestStreamReportsLoss(t *testing.T) {
	for _, tc := range []string{"", "{}\n", "{}\n{\"output\":\"a", "no frame\n", "{}\n" + strings.Repeat("x", maxFrame+1)} {
		if err := Receive(strings.NewReader(tc), func() {}, func(Frame) {}); !errors.Is(err, ErrLost) {
			t.Errorf("%.20q: %v", tc, err)
		}
	}
	broken := errors.New("broken")
	sender := NewSender(func([]byte) error { return broken }, PowerShell)
	if _, err := sender.Write([]byte(strings.Repeat("x\n", flushSize))); !errors.Is(err, broken) {
		t.Errorf("write: %v", err)
	}
	if err := sender.Keep(nil); !errors.Is(err, broken) {
		t.Errorf("keep: %v", err)
	}
}
