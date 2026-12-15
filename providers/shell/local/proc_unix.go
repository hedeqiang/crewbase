//go:build unix

package local

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

// setGroup puts the child in its own process group so the whole tree can be
// killed at once.
func setGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// killGroup SIGKILLs the process group led by pid.
func killGroup(pid int) {
	if pid > 0 {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
	}
}

func afterStart(*exec.Cmd) {}

// killTree kills pid's group and every process descended from pid, also
// those that left the group (set -m, setsid): a timed-out or cancelled
// command must not leave work running. The tree is stopped first so that
// nothing forks away between the listing and the kill.
func killTree(pid int) {
	if pid <= 0 {
		return
	}
	_ = syscall.Kill(-pid, syscall.SIGSTOP)
	seen := map[int]bool{}
	for range 3 { // stop what forked while the last round was listed
		more := false
		for _, d := range descendants(pid) {
			if !seen[d] {
				seen[d], more = true, true
				_ = syscall.Kill(d, syscall.SIGSTOP)
			}
		}
		if !more {
			break
		}
	}
	killGroup(pid)
	for d := range seen {
		_ = syscall.Kill(-d, syscall.SIGKILL) // the group it may lead
		_ = syscall.Kill(d, syscall.SIGKILL)
	}
}

// descendants lists the processes below pid, from ps.
func descendants(pid int) []int {
	out, err := exec.Command("ps", "-A", "-o", "pid=", "-o", "ppid=").Output()
	if err != nil {
		return nil
	}
	kids := map[int][]int{}
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		p, err1 := strconv.Atoi(f[0])
		pp, err2 := strconv.Atoi(f[1])
		if err1 == nil && err2 == nil {
			kids[pp] = append(kids[pp], p)
		}
	}
	var all []int
	queue := []int{pid}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		for _, k := range kids[p] {
			all = append(all, k)
			queue = append(queue, k)
		}
	}
	return all
}
