//go:build !linux

package podman

import "os/exec"

func cancelPodmanProcessGroup(*exec.Cmd) {}
