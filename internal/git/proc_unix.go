//go:build !windows

package git

import (
	"os"
	"os/exec"
	"syscall"
)

// isolate runs the command in its own process group and kills the whole group
// on cancellation so git's helpers (ssh, credential programs) do not linger.
func isolate(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

// openNoFollow opens path for reading without following a final symlink and
// without blocking on a FIFO.
func openNoFollow(path string) (*os.File, error) {
	return os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
}
