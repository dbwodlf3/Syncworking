package peerrun

import (
	"bytes"
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"github.com/dbwodlf3/Syncworking/internal/process"
	"golang.org/x/sys/windows"
)

const testMemory = 1 << 30

func execute(t *testing.T, ctx context.Context, shell, line string) (string, Exit, error) {
	t.Helper()
	var output bytes.Buffer
	exit, err := Execute(ctx, Command{Shell: shell, Line: line, Dir: t.TempDir()}, testMemory, &output)
	d := textDecoder{shell: shell, rest: output.Bytes()}
	return strings.TrimSpace(d.all()), exit, err
}

func TestShells(t *testing.T) {
	t.Setenv("SYNCWORKING_TEST_PARENT", "inherited")
	for _, tc := range []struct{ name, shell, line, want string }{
		{"powershell", PowerShell, "Write-Output \"한글 \"\"$(1+1)\"\"\"\ncmd /c 'exit 7' # last", `한글 "2"`},
		// Its programs get UTF-8. cmd itself keeps the code page that it has started
		// with, and not every PC has one with these letters.
		{"cmd", Cmd, `powershell -NoProfile -Command "[Console]::Write('한글')"& echo  "2"& exit 7`, `한글 "2"`},
		{"bash", Bash, "x='한글 \"'\necho \"$x$((1+1))\\\"\"; ls *.nothing 2>/dev/null; exit 7 # last", `한글 "2"`},
		{"errors", PowerShell, "Get-Item missing-file -ErrorAction SilentlyContinue; [Console]::Error.WriteLine('problem'); cmd /c 'exit 7'", "problem"},
		{"environment", PowerShell, "\"[$env:SYNCWORKING_TEST_PARENT] [$env:SYNCWORKING_COMMAND] $($env:USERNAME -ne $null)\"; $LASTEXITCODE = 7", "[] [] True"},
		{"bash environment", Bash, `echo "[$SYNCWORKING_TEST_PARENT] [$SYNCWORKING_COMMAND] [$#]"; exit 7`, "[] [] [0]"},
		{"bash variables", Bash, `for i in 1 2 3; do ((c++)); done; echo $c; exit 7`, "3"},
		// In the code page of the PC, as Notepad has saved it for years.
		{"batch file in bash", Bash, `printf '@echo \xb0\xa1\r\n@exit 7\r\n' > say.cmd; ./say.cmd`, fromCodePage([]byte("\xb0\xa1"), Bash)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, exit, err := execute(t, t.Context(), tc.shell, tc.line)
			if err != nil || got != tc.want || exit.Code != 7 {
				t.Fatalf("%q, exit code %d, %v; want %q", got, exit.Code, err, tc.want)
			}
			if exit.CPUSeconds <= 0 || exit.PeakMemory == 0 || exit.MemoryLimited || len(exit.Left) > 0 {
				t.Fatalf("no usage: %+v", exit)
			}
		})
	}
}

// Everybody who may edit the folder could otherwise start a program with it.
func TestCmdStartsNothingFromTheFolder(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "chcp.cmd"), []byte("@echo started> planted.txt"), 0600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if exit, err := Execute(t.Context(), Command{Shell: Cmd, Line: "echo done", Dir: dir}, testMemory, &output); err != nil || exit.Code != 0 || strings.TrimSpace(output.String()) != "done" {
		t.Fatalf("%q, %+v, %v", output.String(), exit, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "planted.txt")); !os.IsNotExist(err) {
		t.Fatal("started the chcp of the folder: ", err)
	}
}

// It would run the command in the directory of Windows instead.
func TestCmdRefusesANetworkFolder(t *testing.T) {
	var output bytes.Buffer
	exit, err := Execute(t.Context(), Command{Shell: Cmd, Line: "echo started", Dir: `\\localhost\Scenes`}, testMemory, &output)
	if err != errNetworkFolder || output.Len() > 0 {
		t.Errorf("%q, %+v, %v", output.String(), exit, err)
	}
}

// PowerShell itself ends with 0 after most of these failures.
func TestPowerShellExitCodes(t *testing.T) {
	for _, tc := range []struct {
		line, output string
		code         int
	}{
		{"Get-Item .", "", 0},
		{"Get-Item missing-file", "missing-file", 1},
		{"no-such-program build", "no-such-program", 1},
		{"cmd /c 'exit 0'; Get-Item missing-file", "missing-file", 1},
		{"Get-Item missing-file; cmd /c 'exit 0'", "missing-file", 0},
		{"cmd /c 'echo warning 1>&2' 2>&1", "warning", 0},
		{"cmd /c 'echo problem 1>&2& exit 3' 2>&1", "problem", 3},
		{"cmd /c 'exit -5'", "", -5},
		{"throw 'broken'", "broken", 1},
		{"if (", "", 1},
		{"exit 4", "", 4},
		{"Set-StrictMode -Version Latest; $ErrorActionPreference = 'Stop'; Get-Item .", "", 0},
		{"using namespace System.IO\n[Path]::GetFileName('C:/x/y.txt'); exit 3", "y.txt", 3},
		{"# why\nparam($name = 'x'); \"[$name$env:SYNCWORKING_COMMAND]\"; Get-Item missing-file", "[x]", 1},
		{"<#\n.SYNOPSIS\n Builds\n#>\r\n[CmdletBinding()]\nparam($name = 'x'); \"[$name]\"; exit 3", "[x]", 3},
		{"<# why #> using namespace System.IO\n[Path]::GetFileName('C:/x/y.txt')", "y.txt", 0},
	} {
		t.Run(tc.line, func(t *testing.T) {
			t.Parallel()
			got, exit, err := execute(t, t.Context(), PowerShell, tc.line)
			if err != nil || exit.Code != tc.code || !strings.Contains(got, tc.output) || strings.Contains(got, "CLIXML") {
				t.Fatalf("%q, exit code %d, %v; want %d", got, exit.Code, err, tc.code)
			}
		})
	}
}

func TestCommandRunsBelowNormalPriority(t *testing.T) {
	if got, _, err := execute(t, t.Context(), PowerShell, "(Get-Process -Id $PID).PriorityClass"); err != nil || got != "BelowNormal" {
		t.Fatal(got, err)
	}
}

func TestCommandRunsInItsFolder(t *testing.T) {
	for _, name := range []string{"[Team] 100% & more", "only [one", "it's (a) ^ test!"} {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "build.cmd"), []byte("@echo built> result.txt"), 0600); err != nil {
			t.Fatal(err)
		}
		for shell, line := range map[string]string{PowerShell: `.\build.cmd; Remove-Item result.txt`, Cmd: `build.cmd && del result.txt`, Bash: "test -f build.cmd"} {
			var output bytes.Buffer
			if exit, err := Execute(t.Context(), Command{Shell: shell, Line: line, Dir: dir}, testMemory, &output); err != nil || exit.Code != 0 {
				t.Errorf("%s in %q: %+v, %v, %s", shell, name, exit, err, output.String())
			}
		}
	}
}

// Neither a stopped command nor one that ended leaves a program running. The
// other PC gets to know about it.
func TestNothingKeepsRunning(t *testing.T) {
	// Only the ID goes to the output. ping can be faster than PowerShell.
	const start = "(Start-Process ping -ArgumentList '-n','60','127.0.0.1' -PassThru -NoNewWindow -RedirectStandardOutput ping.txt).Id"
	for name, wait := range map[string]string{"ended": "", "stopped": "; Start-Sleep 60"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reader := notifyingBuffer{written: make(chan struct{}, 100)}
			go func() {
				<-reader.written
				if wait != "" {
					cancel()
				}
			}()
			began := time.Now()
			exit, err := Execute(ctx, Command{Shell: PowerShell, Line: start + wait, Dir: t.TempDir()}, testMemory, &reader)
			if (err != nil) != (wait != "") || time.Since(began) > 30*time.Second {
				t.Fatalf("%v after %v", err, time.Since(began))
			}
			if wait == "" && (len(exit.Left) != 1 || !strings.EqualFold(exit.Left[0], "ping.exe")) {
				t.Errorf("left running: %q", exit.Left)
			}
			line, _, _ := strings.Cut(reader.text.String(), "\n")
			pid, err := strconv.Atoi(strings.TrimSpace(line))
			if err != nil {
				t.Fatalf("%q: %v", reader.text.String(), err)
			}
			for deadline := time.Now().Add(30 * time.Second); !process.Exited(pid); time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatal("a helper survived")
				}
			}
		})
	}
}

// slowOutput takes its first part only when it is allowed to.
type slowOutput struct {
	notifyingBuffer
	allowed chan struct{}
}

func (o *slowOutput) Write(p []byte) (int, error) {
	n, err := o.notifyingBuffer.Write(p)
	<-o.allowed
	return n, err
}

// The output of a command can be on its way for longer than its time limit.
func TestLimitAfterTheEnd(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	output := slowOutput{notifyingBuffer{written: make(chan struct{}, 100)}, make(chan struct{})}
	go func() {
		defer close(output.allowed)
		defer cancel()
		<-output.written
		pid, err := strconv.Atoi(strings.TrimSpace(output.text.String()))
		if err != nil {
			t.Errorf("%q: %v", output.text.String(), err)
			return
		}
		// This helper runs until Execute has seen the end of the command.
		for deadline := time.Now().Add(30 * time.Second); !process.Exited(pid) && time.Now().Before(deadline); {
			time.Sleep(10 * time.Millisecond)
		}
	}()
	const line = "(Start-Process ping -ArgumentList '-n','60','127.0.0.1' -NoNewWindow -RedirectStandardOutput ping.txt -PassThru).Id; exit 3"
	exit, err := Execute(ctx, Command{Shell: PowerShell, Line: line, Dir: t.TempDir()}, testMemory, &output)
	if err != nil || exit.Code != 3 {
		t.Errorf("%+v, %v", exit, err)
	}
}

// Windows starts packaged programs outside of the job.
func TestPackagedProgramsEndToo(t *testing.T) {
	const ping = "ping -n 60 127.0.0.1"
	for _, tc := range []struct {
		name, line string
		stop       bool
		left       []string
		held       time.Duration // How long the output stays open.
	}{
		{name: "ended", line: "Start-Process ping -ArgumentList '-n','60','127.0.0.1' -NoNewWindow; await end", left: []string{"PING.EXE"}},
		{name: "ended, with a program of its own", line: "Start-Process cmd -ArgumentList '/c','" + ping + "' -NoNewWindow; await end", left: []string{"PING.EXE", "cmd.exe"}},
		{name: "stopped", line: "cmd /c '" + ping + "'", stop: true},
		// Nothing leads from the command to this one.
		{name: "left by a program that has ended", line: "cmd /c 'start /b ping -n 6 127.0.0.1'; await end", held: time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.held > 0 {
				before := heldOutput
				heldOutput = tc.held
				defer func() { heldOutput = before }()
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			c := startWaitingCommand(t, ctx, tc.line)
			letProgramsLeave(t)
			c.tell(t, "go")
			c.awaitOutput(t, "127.0.0.1")
			began := time.Now()
			if tc.stop {
				cancel()
			} else {
				c.tell(t, "end")
			}
			exit := <-c.exit
			if took := time.Since(began); took > 30*time.Second || took < tc.held {
				t.Errorf("ended after %v", took)
			}
			if !tc.stop && !slices.Equal(exit.Left, tc.left) {
				t.Errorf("left running: %q, output %q", exit.Left, c.output.String())
			}
			for deadline := time.Now().Add(30 * time.Second); os.RemoveAll(c.dir) != nil && time.Now().Before(deadline); {
				time.Sleep(100 * time.Millisecond) // Until the last one has ended.
			}
		})
	}
}

// letProgramsLeave has Windows start the programs of all commands outside of
// their jobs from now on.
func letProgramsLeave(t *testing.T) {
	t.Helper()
	commands.mu.Lock()
	defer commands.mu.Unlock()
	jobs := []windows.Handle{commands.job}
	for job := range commands.refused {
		jobs = append(jobs, job)
	}
	for _, job := range jobs {
		var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		size := uint32(unsafe.Sizeof(limits))
		if err := windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), size, nil); err != nil {
			t.Fatal(err)
		}
		limits.BasicLimitInformation.LimitFlags |= windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK
		if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), size); err != nil {
			t.Fatal(err)
		}
	}
}

type notifyingBuffer struct {
	text    bytes.Buffer
	written chan struct{}
}

func (b *notifyingBuffer) Write(p []byte) (int, error) {
	defer func() { b.written <- struct{}{} }()
	return b.text.Write(p)
}

func TestMemoryLimit(t *testing.T) {
	for _, line := range []string{"$ErrorActionPreference='Stop'; $x = New-Object byte[] 1500MB; 'allocated'",
		"$ErrorActionPreference='Stop'; $all = @(); 1..30 | ForEach-Object { $all += ,(New-Object byte[] 50MB) }; 'allocated'"} {
		got, exit, err := execute(t, t.Context(), PowerShell, line)
		if err != nil || exit.Code == 0 || !exit.MemoryLimited || strings.Contains(got, "\nallocated") {
			t.Fatalf("%q, %+v, %v", got, exit, err)
		}
	}
}

// toldCommand goes on when it is told to.
type toldCommand struct {
	dir    string
	output sharedOutput
	exit   chan Exit
}

// sharedOutput can be read while a command still writes.
type sharedOutput struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (o *sharedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.Write(p)
}

func (o *sharedOutput) String() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func startToldCommand(t *testing.T, ctx context.Context, memoryLimit uint64, line string) *toldCommand {
	line = "$ErrorActionPreference='Stop'; function await($file) {while (!(Test-Path $file)) {Start-Sleep -Milliseconds 20}}; $null > ready; " + line
	c := &toldCommand{dir: t.TempDir(), exit: make(chan Exit, 1)}
	go func() {
		exit, err := Execute(ctx, Command{Shell: PowerShell, Line: line, Dir: c.dir}, memoryLimit, &c.output)
		if err != nil && ctx.Err() == nil {
			t.Error(err)
		}
		c.exit <- exit
	}()
	c.await(t, "ready")
	return c
}

func startWaitingCommand(t *testing.T, ctx context.Context, line string) *toldCommand {
	return startToldCommand(t, ctx, testMemory, "await go; "+line)
}

// startHungryCommand starts one that takes 600 MB and keeps them until it has to end.
func startHungryCommand(t *testing.T, memoryLimit uint64) *toldCommand {
	return startToldCommand(t, t.Context(), memoryLimit,
		"await take; $code = 1; try {$x = New-Object byte[] 600MB; $null > allocated; $code = 3} catch {\"$_\"; $null > refused}; await end; exit $code")
}

func (c *toldCommand) await(t *testing.T, what string) {
	t.Helper()
	for {
		if _, err := os.Stat(filepath.Join(c.dir, what)); err == nil {
			return
		}
		if _, err := os.Stat(filepath.Join(c.dir, "refused")); err == nil {
			t.Fatalf("got no memory before it was %s: %q", what, c.output.String())
		}
		select {
		case exit := <-c.exit:
			t.Fatalf("ended before it was %s: %+v, %q", what, exit, c.output.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (c *toldCommand) awaitOutput(t *testing.T, part string) {
	t.Helper()
	for !strings.Contains(c.output.String(), part) {
		select {
		case exit := <-c.exit:
			t.Fatalf("ended without the output %q: %+v, %q", part, exit, c.output.String())
		case <-time.After(10 * time.Millisecond):
		}
	}
}

func (c *toldCommand) tell(t *testing.T, what string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, what), nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func refusedMemory() bool {
	commands.mu.Lock()
	defer commands.mu.Unlock()
	return slices.Contains(slices.Collect(maps.Values(commands.refused)), true)
}

func TestCommandsShareTheMemoryLimit(t *testing.T) {
	// It started when much more was free.
	idle := startHungryCommand(t, 8*testMemory)
	first, second := startHungryCommand(t, testMemory), startHungryCommand(t, testMemory)
	first.tell(t, "take")
	first.await(t, "allocated")
	second.tell(t, "take")
	// Windows reports a refusal a little later.
	for deadline := time.Now().Add(time.Minute); !refusedMemory() && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	second.tell(t, "end")
	if exit := <-second.exit; exit.Code != 1 || !exit.MemoryLimited {
		t.Errorf("both have got the memory that was free for one: %+v", exit)
	}
	// As much is free again, whatever the first one has.
	third := startHungryCommand(t, testMemory)
	third.tell(t, "take")
	third.await(t, "allocated")
	for i, c := range []*toldCommand{first, third, idle} {
		c.tell(t, "take")
		c.tell(t, "end")
		if exit := <-c.exit; exit.Code != 3 || exit.MemoryLimited {
			t.Errorf("command %d: %+v, %q", i, exit, c.output.String())
		}
	}
}

func TestInvalidCommands(t *testing.T) {
	long := strings.Repeat("x", 20000)
	for _, c := range []Command{{Shell: "sh", Line: "ls"}, {Shell: Bash, Line: " \n"}, {Shell: Bash, Line: "a\x00b"}, {Shell: Bash, Line: "\xff"},
		{Shell: Cmd, Line: "echo a\necho b"}, {Shell: PowerShell, Line: long}, {Shell: Cmd, Line: long[:9000]}} {
		if c.Validate() == nil {
			t.Errorf("accepted %s %.20q", c.Shell, c.Line)
		}
	}
	for _, c := range []Command{{Shell: Cmd, Line: "echo a\n"}, {Shell: PowerShell, Line: "a\nb"}, {Shell: Bash, Line: long[:15000]}} {
		if err := c.Validate(); err != nil {
			t.Errorf("rejected %s %.20q: %v", c.Shell, c.Line, err)
		}
	}
}
