package process

import (
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// StartOwned starts cmd and ends it with this process, however this process
// ends. The returned function waits for cmd to exit and then ends the helpers
// it left running. Ending the context of cmd ends all of them too.
func StartOwned(cmd *exec.Cmd) (wait func() error, err error) {
	job, err := newJob()
	if err != nil {
		return nil, err
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = new(syscall.SysProcAttr)
	}
	// A helper started before cmd belongs to the job would stay outside it.
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if cmd.Cancel != nil {
		cmd.Cancel = func() error {
			endJob(job)
			return cmd.Process.Kill()
		}
	}
	if err := cmd.Start(); err != nil {
		windows.CloseHandle(job)
		return nil, err
	}
	if err := own(job, cmd.Process); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		windows.CloseHandle(job)
		return nil, err
	}
	return func() error {
		defer windows.CloseHandle(job)
		err := cmd.Wait()
		endJob(job)
		return err
	}, nil
}

// Windows ends every process in this job when its last handle closes, which
// also happens when this process crashes or is ended in Task Manager.
func newJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
		BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE},
	}
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); err != nil {
		windows.CloseHandle(job)
		return 0, err
	}
	return job, nil
}

// Looking up the child's only thread instead would list every thread of the PC.
var resumeProcess = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")

// own puts the suspended child into the job and lets it run.
func own(job windows.Handle, child *os.Process) error {
	var failed error
	err := child.WithHandle(func(handle uintptr) {
		if failed = windows.AssignProcessToJobObject(job, windows.Handle(handle)); failed != nil {
			return
		}
		result, _, _ := resumeProcess.Call(handle)
		if status := windows.NTStatus(result); status != windows.STATUS_SUCCESS {
			failed = status
		}
	})
	if err != nil {
		return err
	}
	return failed
}

// endJob ends every process of the job and returns when they are gone, so that
// the caller can remove the files they had open.
func endJob(job windows.Handle) {
	// JOBOBJECT_BASIC_PROCESS_ID_LIST. A longer list is cut, and the processes
	// beyond it end without being waited for.
	var members struct {
		assigned, listed uint32
		ids              [256]uintptr
	}
	_ = windows.QueryInformationJobObject(job, windows.JobObjectBasicProcessIdList,
		uintptr(unsafe.Pointer(&members)), uint32(unsafe.Sizeof(members)), nil)
	var ending []windows.Handle
	for _, id := range members.ids[:members.listed] {
		if process, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(id)); err == nil {
			ending = append(ending, process)
		}
	}
	_ = windows.TerminateJobObject(job, 1)
	deadline := time.Now().Add(endLimit)
	for _, process := range ending {
		_, _ = windows.WaitForSingleObject(process, uint32(max(0, time.Until(deadline).Milliseconds())))
		windows.CloseHandle(process)
	}
}
