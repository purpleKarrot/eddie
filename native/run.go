package native

import (
	"context"
	"os/exec"

	"chorse.dev/eddie"
)

func init() {
	eddie.RegisterBackend("native", run)
}

func run(ctx context.Context, c *eddie.Cmd) error {
	cmd := exec.CommandContext(ctx, c.Args[0], c.Args[1:]...)
	cmd.Dir = c.Dir
	cmd.Env = c.Env
	cmd.Stdout, cmd.Stderr = c.Stdout, c.Stderr
	return cmd.Run()
}
