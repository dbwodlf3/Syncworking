package peerrun

import (
	"cmp"
	"context"
	"errors"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// The command reaches bash in the environment, because its own parser for
// Windows command lines treats some quotes and wildcards differently.
const commandVariable = "SYNCWORKING_COMMAND"

var (
	errNoBash        = errors.New("Git Bash is not installed on that PC; use powershell or cmd")
	errNetworkFolder = errors.New("cmd cannot work in a network folder, and that PC's copy is in one; use powershell or bash")

	// Nothing but comments may come before these words of PowerShell, and
	// attributes before param.
	comesFirst = regexp.MustCompile(`(?is)^\s*((#[^\n]*\n|<#.*?#>|\[CmdletBinding\([^)]*\)\])\s*)*(using|param)\b`)

	kernel32                  = windows.NewLazySystemDLL("kernel32.dll")
	getProcessMemoryInfo      = kernel32.NewProc("K32GetProcessMemoryInfo")
	getQueuedCompletionStatus = kernel32.NewProc("GetQueuedCompletionStatus")
	isProcessInJob            = kernel32.NewProc("IsProcessInJob")
)

// heldOutput is how long Execute waits for the end of the output once the
// command has ended. A connection slower than that counts as lost.
var heldOutput = Lost

// Execute runs c with the rights of this Windows account and returns when it
// and everything it started have ended. It can commit at most memoryLimit
// bytes. From its start on, that is also all that the running commands together
// can take on top of what they have then. Packaged programs count for neither
// (see terminate). Ending ctx ends this command.
func Execute(ctx context.Context, c Command, memoryLimit uint64, output io.Writer) (Exit, error) {
	cmd, err := c.windows()
	if err != nil {
		return Exit{}, err
	}
	job, err := newJob(memoryLimit)
	if err != nil {
		return Exit{}, err
	}
	// Windows ends the processes in the job with its last handle, which also
	// closes when this process crashes.
	defer windows.CloseHandle(job)
	all, err := commands.enter(job, memoryLimit)
	if err != nil {
		return Exit{}, err
	}
	defer commands.leave(job)
	reader, writer, err := os.Pipe()
	if err != nil {
		return Exit{}, err
	}
	defer reader.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	err = cmd.Start()
	writer.Close()
	if err != nil {
		return Exit{}, err
	}
	shell, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err == nil {
		defer windows.CloseHandle(shell)
		err = own(cmd.Process, all, job)
	}
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return Exit{}, err
	}
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		_, _ = io.Copy(output, reader)
	}()
	terminated := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(terminated)
		terminate(job, shell)
	})
	defer func() {
		if !stop() {
			<-terminated // It still uses the handle.
		}
	}()
	err = cmd.Wait()
	stopped := ctx.Err() // The output can take longer.
	// A helper left behind would keep running unseen and hold the output open.
	left := terminate(job, shell)
	giveUp := time.AfterFunc(heldOutput, func() { reader.Close() })
	<-copied
	giveUp.Stop()
	peak := peakMemory(job)
	exit := Exit{
		Code:       int(int32(cmd.ProcessState.ExitCode())), // Signed, as in PowerShell.
		CPUSeconds: cpuTime(job).Seconds(),
		PeakMemory: min(peak, memoryLimit),
		// The peak includes a request that was refused.
		MemoryLimited: peak > memoryLimit || commands.wasRefused(job),
		Left:          left,
	}
	var failed *exec.ExitError
	if err != nil && !errors.As(err, &failed) {
		return exit, err
	}
	return exit, stopped
}

func (c Command) windows() (*exec.Cmd, error) {
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return nil, err
	}
	// The environment that a new terminal would get. The one of this process is
	// as old as the process and has variables of whatever started it.
	var token windows.Token
	// Without the right to duplicate the token, Windows leaves out USERNAME.
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token); err != nil {
		return nil, err
	}
	defer token.Close()
	environment, err := token.Environ(false)
	if err != nil {
		return nil, err
	}
	var cmd *exec.Cmd
	attributes := &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED}
	switch c.Shell {
	case PowerShell:
		// It sets the console to UTF-8, for the programs that ask it. Without
		// Set-Location, PowerShell takes brackets in the path of its folder for a
		// pattern and starts elsewhere.
		const before = "$ProgressPreference='SilentlyContinue';[Console]::OutputEncoding=$OutputEncoding=[Text.UTF8Encoding]::new($false);" +
			"Set-Location -LiteralPath ([IO.Directory]::GetCurrentDirectory())"
		// With 2>&1, PowerShell counts anything on the stderr of a program as a
		// failure, although the program itself reports success. In strict mode
		// $LASTEXITCODE does not exist before the first program.
		const after = "\n$syncworking=$?\nSet-StrictMode -Off\nif($LASTEXITCODE){exit $LASTEXITCODE}\n" +
			`exit [int](!$syncworking -and !($LASTEXITCODE -eq 0 -and "$($Error[0].FullyQualifiedErrorId)" -like 'NativeCommandError*'))`
		script := before + "\n" + c.Line + after
		if comesFirst.MatchString(c.Line) {
			script = before + ";$syncworking=$env:" + commandVariable + ";Remove-Item Env:" + commandVariable + ";. ([scriptblock]::Create($syncworking))"
			environment = append(environment, commandVariable+"="+c.Line+after)
		}
		cmd = exec.Command(filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"),
			"-NoLogo", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	case Cmd:
		if strings.HasPrefix(c.Dir, `\\`) {
			return nil, errNetworkFolder // It would go on in the directory of Windows.
		}
		cmd = exec.Command(filepath.Join(system, "cmd.exe"))
		// With /s cmd removes the outer quotes and keeps the rest as it is. It
		// would prefer a chcp in the shared folder to the one of Windows.
		attributes.CmdLine = `cmd.exe /d /s /c ""` + filepath.Join(system, "chcp.com") + `" 65001 >nul & ` + strings.TrimSpace(c.Line) + `"`
	case Bash:
		bash, err := gitBash()
		if err != nil {
			return nil, err
		}
		// The console stays as it is, for batch files in the code page of the PC.
		cmd = exec.Command(bash, "-c", `eval "unset `+commandVariable+`; $`+commandVariable+`"`, "bash")
		environment = append(environment, commandVariable+"="+c.Line)
	default:
		return nil, errors.New("unknown shell")
	}
	cmd.Dir, cmd.Env, cmd.SysProcAttr = c.Dir, environment, attributes
	return cmd, nil
}

// gitBash does not accept the bash.exe of the Windows Subsystem for Linux, which
// has another file system.
func gitBash() (string, error) {
	var roots []string
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		if key, err := registry.OpenKey(root, `SOFTWARE\GitForWindows`, registry.QUERY_VALUE); err == nil {
			if path, _, err := key.GetStringValue("InstallPath"); err == nil {
				roots = append(roots, path)
			}
			key.Close()
		}
	}
	if path, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0); err == nil {
		roots = append(roots, filepath.Join(path, "Git"))
	}
	for _, root := range roots {
		bash := filepath.Join(root, "bin", "bash.exe")
		if info, err := os.Stat(bash); err == nil && info.Mode().IsRegular() {
			return bash, nil
		}
	}
	return "", errNoBash
}

// commands is a job around the jobs of all running commands. Without it two of
// them could each take the memory that is free now.
var commands sharedJob

type sharedJob struct {
	mu       sync.Mutex
	job      windows.Handle
	messages windows.Handle          // From Windows about the job.
	refused  map[windows.Handle]bool // Whether a command has been refused memory, by its own job.
}

// enter adds the job of a command. What the others have already is not a part
// of the memory that is free now.
func (s *sharedJob) enter(own windows.Handle, memoryLimit uint64) (windows.Handle, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.refused) > 0 {
		if err := limitJob(s.job, usedMemory(s.job)+memoryLimit); err != nil {
			return 0, err
		}
	} else {
		job, err := newJob(memoryLimit)
		if err != nil {
			return 0, err
		}
		s.job, s.refused = job, make(map[windows.Handle]bool)
		// Only a hint depends on the messages.
		s.messages, _ = windows.CreateIoCompletionPort(windows.InvalidHandle, 0, 0, 1)
		port := struct{ key, port windows.Handle }{port: s.messages}
		_, _ = windows.SetInformationJobObject(job, windows.JobObjectAssociateCompletionPortInformation, uintptr(unsafe.Pointer(&port)), uint32(unsafe.Sizeof(port)))
		go s.watch(s.messages)
	}
	s.refused[own] = false
	return s.job, nil
}

func (s *sharedJob) leave(own windows.Handle) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if delete(s.refused, own); len(s.refused) == 0 {
		windows.CloseHandle(s.job)
		_ = windows.PostQueuedCompletionStatus(s.messages, noMessages, 0, nil)
	}
}

func (s *sharedJob) wasRefused(own windows.Handle) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.refused[own]
}

const noMessages = 0 // Those of Windows begin with 1.

// watch notes which commands Windows refuses memory. The peak of the shared job
// would not tell whose request it was.
func (s *sharedJob) watch(messages windows.Handle) {
	defer windows.CloseHandle(messages)
	for {
		const memoryRefused = 10 // JOB_OBJECT_MSG_JOB_MEMORY_LIMIT
		var message uint32
		var key, process uintptr // A process ID and not the pointer that x/sys expects.
		ok, _, _ := getQueuedCompletionStatus.Call(uintptr(messages), uintptr(unsafe.Pointer(&message)), uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&process)), windows.INFINITE)
		if ok == 0 || message == noMessages {
			return
		}
		if message != memoryRefused {
			continue
		}
		s.mu.Lock()
		for own, already := range s.refused {
			s.refused[own] = already || slices.Contains(processes(own), process)
		}
		s.mu.Unlock()
	}
}

func newJob(memoryLimit uint64) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	if err := limitJob(job, memoryLimit); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

func limitJob(job windows.Handle, memoryLimit uint64) error {
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
			LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_PRIORITY_CLASS | windows.JOB_OBJECT_LIMIT_JOB_MEMORY,
			// The person at this PC goes first.
			PriorityClass: windows.BELOW_NORMAL_PRIORITY_CLASS,
		},
		JobMemoryLimit: uintptr(memoryLimit),
	}
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)))
	return err
}

// own puts the suspended child into the jobs, the outer one first, and lets it
// run. A helper that it started before would stay outside.
func own(child *os.Process, jobs ...windows.Handle) error {
	var assigned error
	if err := child.WithHandle(func(handle uintptr) {
		for _, job := range jobs {
			assigned = cmp.Or(assigned, windows.AssignProcessToJobObject(job, windows.Handle(handle)))
		}
	}); err != nil {
		return err
	}
	if assigned != nil {
		return assigned
	}
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snapshot)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	err = windows.Thread32First(snapshot, &entry)
	for err == nil && entry.OwnerProcessID != uint32(child.Pid) {
		err = windows.Thread32Next(snapshot, &entry)
	}
	if err != nil {
		return err
	}
	thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(thread)
	_, err = windows.ResumeThread(thread)
	return err
}

func cpuTime(job windows.Handle) time.Duration {
	var times struct {
		user, kernel, periodUser, periodKernel    int64 // In units of 100 ns.
		pageFaults, processes, active, terminated uint32
	}
	_ = windows.QueryInformationJobObject(job, windows.JobObjectBasicAccountingInformation, uintptr(unsafe.Pointer(&times)), uint32(unsafe.Sizeof(times)), nil)
	return time.Duration(times.user+times.kernel) * 100
}

func peakMemory(job windows.Handle) uint64 {
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	_ = windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil)
	return uint64(limits.PeakJobMemoryUsed)
}

// usedMemory adds up what the processes in a job have committed now. Windows
// documents only the peak of a job.
func usedMemory(job windows.Handle) (bytes uint64) {
	for _, id := range processes(job) {
		process, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_VM_READ, false, uint32(id))
		if err != nil {
			continue // It has just ended.
		}
		var use struct { // PROCESS_MEMORY_COUNTERS_EX
			size, pageFaults uint32
			_                [8]uintptr
			private          uintptr
		}
		use.size = uint32(unsafe.Sizeof(use))
		_, _, _ = getProcessMemoryInfo.Call(uintptr(process), uintptr(unsafe.Pointer(&use)), unsafe.Sizeof(use))
		windows.CloseHandle(process)
		bytes += uint64(use.private)
	}
	return bytes
}

// terminate ends everything that a command has started, and returns the names
// of the programs that were still running. Windows takes packaged programs out
// of the job, such as Python from the Microsoft Store. The process that has
// started one leads to it.
func terminate(job, shell windows.Handle) (left []string) {
	const access = windows.PROCESS_QUERY_LIMITED_INFORMATION | windows.SYNCHRONIZE
	// Windows gives the ID of a process to no other one while a handle is open.
	var open []windows.Handle
	defer func() {
		for _, process := range open {
			windows.CloseHandle(process)
		}
	}()
	family := make(map[uint32]int64) // When each of them has started.
	if id, _, created := origin(shell); id != 0 {
		family[id] = created
	}
	for _, id := range processes(job) {
		process, err := windows.OpenProcess(access, false, uint32(id))
		if err != nil {
			continue // It has just ended.
		}
		open = append(open, process)
		var inside uint32
		_, _, _ = isProcessInJob.Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&inside)))
		if inside != 0 {
			_, _, family[uint32(id)] = origin(process)
			left = append(left, programName(process))
		}
	}
	_ = windows.TerminateJobObject(job, 1)
	for more := true; more; {
		more = false
		// Until a process has ended, it can start one more.
		for deadline, i := time.Now().Add(time.Second), 0; i < len(open); i++ {
			_, _ = windows.WaitForSingleObject(open[i], uint32(max(time.Until(deadline), 0).Milliseconds()))
		}
		for id, parent := range parents() {
			_, known := family[id]
			since, ours := family[parent]
			if known || !ours {
				continue
			}
			process, err := windows.OpenProcess(access|windows.PROCESS_TERMINATE, false, id)
			if err != nil {
				continue // It has just ended, or it runs as administrator.
			}
			open = append(open, process)
			// An earlier process can have had the ID of the parent.
			if _, by, created := origin(process); by == parent && created >= since {
				left = append(left, programName(process))
				_ = windows.TerminateProcess(process, 1)
				family[id], more = created, true
			}
		}
	}
	slices.Sort(left)
	return slices.DeleteFunc(slices.Compact(left), func(name string) bool { return name == "" || strings.EqualFold(name, "conhost.exe") })
}

// origin returns the ID of a process, and which process has started it when. A
// process that Windows tells nothing about is older than no other one.
func origin(process windows.Handle) (id, parent uint32, created int64) {
	var about windows.PROCESS_BASIC_INFORMATION
	var start, exit, kernel, user windows.Filetime
	if windows.NtQueryInformationProcess(process, windows.ProcessBasicInformation, unsafe.Pointer(&about), uint32(unsafe.Sizeof(about)), nil) != nil ||
		windows.GetProcessTimes(process, &start, &exit, &kernel, &user) != nil {
		return 0, 0, math.MaxInt64
	}
	return uint32(about.UniqueProcessId), uint32(about.InheritedFromUniqueProcessId), start.Nanoseconds()
}

// parents returns the ID of the parent of every process on this PC.
func parents() map[uint32]uint32 {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	found := make(map[uint32]uint32)
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err := windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		found[entry.ProcessID] = entry.ParentProcessID
	}
	return found
}

// programName returns nothing for a process that has ended.
func programName(process windows.Handle) string {
	path := make([]uint16, windows.MAX_LONG_PATH)
	size := uint32(len(path))
	if windows.QueryFullProcessImageName(process, 0, &path[0], &size) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(path[:size]))
}

// processes returns the IDs of the processes in a job.
func processes(job windows.Handle) []uintptr {
	var list struct { // JOBOBJECT_BASIC_PROCESS_ID_LIST
		all, listed uint32
		ids         [4 << 10]uintptr
	}
	_ = windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList, uintptr(unsafe.Pointer(&list)), uint32(unsafe.Sizeof(list)), nil)
	return slices.Clone(list.ids[:list.listed])
}
