//go:build unix

package tools

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// ownProcessGroup runs cmd in a new process group and makes cancelling it
// kill the whole group. beforeKill, when set, runs first with the group id,
// while the processes are still there to be looked at.
func ownProcessGroup(cmd *exec.Cmd, beforeKill func(pgid int)) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if beforeKill != nil {
			beforeKill(cmd.Process.Pid)
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// procSample is one process of a group: its command name and CPU use.
type procSample struct {
	Comm string
	CPU  float64 // percent of one core
}

// sampleGroup lists the processes of a group with ps (Linux and macOS).
func sampleGroup(pgid int) []procSample {
	cmd := exec.Command("ps", "-ax", "-o", "pgid=,pcpu=,comm=")
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var list []procSample
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		if id, err := strconv.Atoi(f[0]); err != nil || id != pgid {
			continue
		}
		cpu, _ := strconv.ParseFloat(strings.Replace(f[1], ",", ".", 1), 64)
		comm := strings.Join(f[2:], " ")
		if i := strings.LastIndexByte(comm, '/'); i >= 0 {
			comm = comm[i+1:]
		}
		list = append(list, procSample{comm, cpu})
	}
	return list
}
