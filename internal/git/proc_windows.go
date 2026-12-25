//go:build windows

package git

import (
	"os"
	"os/exec"
)

// isolate is a no-op on Windows: the default cancellation kills the process.
func isolate(cmd *exec.Cmd) {}

// openNoFollow opens path for reading (the agent does not run on Windows).
func openNoFollow(path string) (*os.File, error) { return os.Open(path) }
