package podman

import (
	"os"
	"os/exec"
	"syscall"
)

func cancelPodmanProcessGroup(cmd *exec.Cmd) {
	// The rootless Podman launcher forks before joining its user namespace.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != syscall.ESRCH {
			return err
		}
		return os.ErrProcessDone
	}
}
