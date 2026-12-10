package podman

import (
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"chorse.dev/eddie"
)

const cleanupTimeout = 30 * time.Second

func init() {
	eddie.RegisterBackend("podman", runCommand)
}

func runCommand(ctx context.Context, cmd *eddie.Cmd) error {
	name := "eddie-" + rand.Text()
	return run(ctx, name, runArgs(cmd, name), cmd.Stdout, cmd.Stderr)
}

func podman(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "podman", append([]string{"--remote=false"}, args...)...)
	cancelPodmanProcessGroup(cmd)
	return cmd
}

func runArgs(cmd *eddie.Cmd, name string) []string {
	if len(cmd.Args) == 0 || cmd.Args[0] == "" {
		panic("eddie: Args must start with an executable name")
	}
	entrypoint, _ := json.Marshal(cmd.Args)
	args := []string{
		"run", "--rm", "--pull=never", "--runtime=krun", "--name=" + name,
		"--userns=host", "--pid=private", "--ipc=private", "--uts=private", "--cgroupns=private",
		"--privileged=false", "--security-opt=no-new-privileges", "--cap-drop=all", "--seccomp-policy=default",
		"--image-volume=ignore", "--log-driver=none", "--no-healthcheck", "--systemd=false", "--sdnotify=ignore", "--restart=no",
		"--env-host=false", "--http-proxy=false", "--sig-proxy=false", "--interactive=false", "--tty=false", "--detach-keys=",
		"--entrypoint=" + string(entrypoint),
	}
	if cmd.Network != "" {
		args = append(args, "--network="+cmd.Network)
	}
	if cmd.CPUs != 0 {
		args = append(args, "--annotation=krun.cpus="+strconv.Itoa(cmd.CPUs))
	}
	if cmd.MemoryMiB != 0 {
		args = append(args, "--annotation=krun.ram_mib="+strconv.Itoa(cmd.MemoryMiB))
	}
	if cmd.Dir != "" {
		args = append(args, "--workdir="+cmd.Dir)
	}
	for _, entry := range cmd.Env {
		if !strings.ContainsRune(entry, '=') {
			entry += "="
		}
		args = append(args, "--env="+entry)
	}
	for _, mount := range cmd.Mounts {
		access := "ro"
		if mount.Writable {
			access = "rw"
		}
		var fields strings.Builder
		_ = csv.NewWriter(&fields).WriteAll([][]string{{
			"type=bind", "src=" + mount.HostPath, "target=" + mount.GuestPath,
			"bind-nonrecursive", "bind-propagation=private", access, "nodev", "nosuid",
		}})
		args = append(args, "--mount="+strings.TrimSuffix(fields.String(), "\n"))
	}
	return append(args, "--", cmd.Image)
}

func run(ctx context.Context, name string, args []string, stdout, stderr io.Writer) error {
	process := podman(ctx, args...)
	process.Stdout, process.Stderr = stdout, stderr
	err := process.Run()
	canceled := ctx.Err()
	if canceled == nil {
		return err
	}
	if err == nil {
		err = canceled
	} else if !errors.Is(err, canceled) {
		err = errors.Join(canceled, err)
	}
	if process.Process == nil {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	remove := podman(cleanup, "rm", "--force", "--ignore", "--volumes", "--time=0", "--", name)
	remove.WaitDelay = 2 * time.Second
	_, cleanupErr := remove.Output()
	if cleanupErr != nil {
		return errors.Join(err, cleanupErr)
	}
	return err
}
