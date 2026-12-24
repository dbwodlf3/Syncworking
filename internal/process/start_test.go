package process

import (
	"bufio"
	"context"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	switch os.Getenv("SYNCWORKING_PROCESS_FIXTURE") {
	case "child":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "parent":
		child := exec.Command(os.Args[0])
		child.Env = append(os.Environ(), "SYNCWORKING_PROCESS_FIXTURE=child")
		if _, err := StartOwned(child); err != nil {
			os.Stdout.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Stdout.WriteString(strconv.Itoa(child.Process.Pid) + "\n")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "tool", "launcher":
		// An ordinary program knows nothing about jobs or process groups.
		helper := exec.Command(os.Args[0])
		helper.Env = append(os.Environ(), "SYNCWORKING_PROCESS_FIXTURE=child")
		helper.Stdout = os.Stdout
		if err := helper.Start(); err != nil {
			os.Exit(1)
		}
		os.Stdout.WriteString(strconv.Itoa(helper.Process.Pid) + "\n")
		if os.Getenv("SYNCWORKING_PROCESS_FIXTURE") == "tool" {
			time.Sleep(time.Minute)
		}
		_, _ = io.Copy(io.Discard, os.Stdin) // Until the test has the ID.
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestOwnedProcessEndsWithKilledParent(t *testing.T) {
	if runtime.GOOS != "windows" && runtime.GOOS != "linux" {
		t.Skip("this system cannot tie a child to its parent")
	}
	parent := exec.Command(os.Args[0])
	parent.Env = append(os.Environ(), "SYNCWORKING_PROCESS_FIXTURE=parent")
	output, err := parent.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := parent.Start(); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(output).ReadString('\n')
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("no child process: %q", line)
	}
	if Exited(child) {
		t.Fatal("the child ended before its parent")
	}
	if err := parent.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = parent.Wait()
	for deadline := time.Now().Add(10 * time.Second); !Exited(child); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the child outlived its killed parent")
		}
	}
}

func TestOwnedProcessReportsExit(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	wait, err := StartOwned(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := StartOwned(exec.Command("missing-syncworking-fixture")); err == nil {
		t.Fatal("a missing program started")
	}
}

func TestOwnedProcessEndsWithItsHelpers(t *testing.T) {
	for _, tc := range []struct {
		fixture   string
		cancelled bool
	}{{"tool", true}, {"launcher", false}} {
		t.Run(tc.fixture, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			cmd := exec.CommandContext(ctx, os.Args[0])
			cmd.Env = append(os.Environ(), "SYNCWORKING_PROCESS_FIXTURE="+tc.fixture)
			output := make(helperPID, 1)
			cmd.Stdout, cmd.WaitDelay = output, 100*time.Millisecond
			input, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() { result <- RunOwned(cmd) }()
			helper := <-output
			input.Close()
			if tc.cancelled {
				if Exited(helper) {
					t.Error("the helper ended before the cancellation")
				}
				cancel()
			}
			select {
			case err := <-result:
				if (err != nil) != tc.cancelled {
					t.Error(err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("the program did not end")
			}
			if !Exited(helper) {
				t.Error("the helper outlived the program that started it")
			}
		})
	}
}

// helperPID receives the only line that the fixture prints.
type helperPID chan int

func (c helperPID) Write(p []byte) (int, error) {
	pid, err := strconv.Atoi(strings.TrimSpace(string(p)))
	c <- pid
	return len(p), err
}
