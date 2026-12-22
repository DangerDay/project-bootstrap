//go:build windows

package landing

import (
	"errors"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

const stillActive = 259

// pidAlive reports whether a process with this id is running.
func pidAlive(pid int) bool {
	h, err := syscall.OpenProcess(syscall.PROCESS_QUERY_INFORMATION, false, uint32(pid))
	if err != nil {
		// Access denied means it exists.
		return err == syscall.ERROR_ACCESS_DENIED
	}
	defer syscall.CloseHandle(h)
	var code uint32
	if syscall.GetExitCodeProcess(h, &code) != nil {
		return true
	}
	return code == stillActive
}

// shellCommand runs command under the named shell. cmd gets the command line verbatim, as
// typed in a console; sh gets it as one -c argument.
func shellCommand(shell, shPath, command string) *exec.Cmd {
	if shell == "cmd" {
		c := exec.Command("cmd.exe")
		c.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd.exe /d /s /c "` + command + `"`}
		return c
	}
	return exec.Command(shPath, "-c", command)
}

var (
	kernel32                = syscall.NewLazyDLL("kernel32.dll")
	ntdll                   = syscall.NewLazyDLL("ntdll.dll")
	procCreateJobObject     = kernel32.NewProc("CreateJobObjectW")
	procSetInformationJob   = kernel32.NewProc("SetInformationJobObject")
	procAssignProcessToJob  = kernel32.NewProc("AssignProcessToJobObject")
	procTerminateJobObject  = kernel32.NewProc("TerminateJobObject")
	procQueryInformationJob = kernel32.NewProc("QueryInformationJobObject")
	procNtResumeProcess     = ntdll.NewProc("NtResumeProcess")
)

const (
	createSuspended            = 0x00000004
	jobObjectExtendedLimitInfo = 9
	jobObjectBasicAccounting   = 1
	jobLimitKillOnJobClose     = 0x00002000
	processSetQuota            = 0x0100
	processTerminate           = 0x0001
	processSuspendResume       = 0x0800
)

type ioCounters struct {
	ReadOperationCount, WriteOperationCount, OtherOperationCount uint64
	ReadTransferCount, WriteTransferCount, OtherTransferCount    uint64
}

type jobBasicLimit struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type jobExtendedLimit struct {
	BasicLimitInformation jobBasicLimit
	IoInfo                ioCounters
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

type jobBasicAccounting struct {
	TotalUserTime, TotalKernelTime, ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime int64
	TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalTerminatedProcesses     uint32
}

// procTree is the harness and everything it starts. On Windows that is a job object the
// process joins before it runs (it starts suspended), so every descendant is in the job and
// one call kills them all; closing the job kills any left behind.
type procTree struct {
	cmd *exec.Cmd
	job syscall.Handle
}

func newTree(cmd *exec.Cmd) *procTree {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP | createSuspended
	return &procTree{cmd: cmd}
}

// started puts the suspended process in a new job, then lets it run.
func (t *procTree) started() error {
	pid := uint32(t.cmd.Process.Pid)
	h, err := syscall.OpenProcess(processSetQuota|processTerminate|processSuspendResume|syscall.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.cmd.Process.Kill()
		return err
	}
	defer syscall.CloseHandle(h)
	job, _, callErr := procCreateJobObject.Call(0, 0)
	if job != 0 {
		t.job = syscall.Handle(job)
		var info jobExtendedLimit
		info.BasicLimitInformation.LimitFlags = jobLimitKillOnJobClose
		procSetInformationJob.Call(job, jobObjectExtendedLimitInfo, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
		if ok, _, _ := procAssignProcessToJob.Call(job, uintptr(h)); ok == 0 {
			syscall.CloseHandle(t.job)
			t.job = 0
		}
	}
	if status, _, _ := procNtResumeProcess.Call(uintptr(h)); status != 0 {
		t.cmd.Process.Kill()
		return errors.New("could not resume the harness process")
	}
	// Without a job (callErr), kill falls back to taskkill.s tree walk.
	_ = callErr
	return nil
}

// kill ends the whole tree and waits briefly until every process in it is gone, so the log
// file is free when the caller reads it.
func (t *procTree) kill() {
	if t.job != 0 {
		procTerminateJobObject.Call(uintptr(t.job), 1)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var acct jobBasicAccounting
			ok, _, _ := procQueryInformationJob.Call(uintptr(t.job), jobObjectBasicAccounting, uintptr(unsafe.Pointer(&acct)), unsafe.Sizeof(acct), 0)
			if ok == 0 || acct.ActiveProcesses == 0 {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if t.cmd.Process != nil {
		exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(t.cmd.Process.Pid)).Run()
		t.cmd.Process.Kill()
	}
}

// close releases the job; anything the harness left running dies with it.
func (t *procTree) close() {
	if t.job != 0 {
		procTerminateJobObject.Call(uintptr(t.job), 1)
		syscall.CloseHandle(t.job)
		t.job = 0
	}
}
