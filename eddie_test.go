package eddie_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"testing"

	"chorse.dev/eddie"
)

func TestRunDispatchesToRegisteredBackend(t *testing.T) {
	ctx := t.Context()
	cmd := eddie.Cmd{Backend: "test-" + rand.Text(), Args: []string{"command"}}
	want := errors.New("execution failed")
	eddie.RegisterBackend(cmd.Backend, func(gotCtx context.Context, got *eddie.Cmd) error {
		if gotCtx != ctx || got != &cmd {
			t.Fatal("Run changed the context or command")
		}
		return want
	})
	if err := cmd.Run(ctx); err != want {
		t.Fatalf("Run returned %v, want %v", err, want)
	}
}

func TestRunRejectsUnregisteredBackend(t *testing.T) {
	for _, name := range []string{"", "native", "podman", "unknown"} {
		cmd := eddie.Cmd{Backend: name}
		if err := cmd.Run(t.Context()); err == nil || err.Error() != fmt.Sprintf("unregistered backend %q", name) {
			t.Errorf("Run with backend %q returned %v, want unregistered backend error", name, err)
		}
	}
}

func TestRegisterBackendPanicsOnInvalidRegistration(t *testing.T) {
	run := func(context.Context, *eddie.Cmd) error { return nil }
	name := "test-" + rand.Text()
	eddie.RegisterBackend(name, run)
	for _, tc := range []struct {
		description string
		name        string
		run         eddie.BackendFunc
	}{
		{"duplicate", name, run},
		{"empty name", "", run},
		{"nil function", "test-" + rand.Text(), nil},
	} {
		t.Run(tc.description, func(t *testing.T) {
			defer func() {
				if recover() == nil {
					t.Error("RegisterBackend returned without panicking")
				}
			}()
			eddie.RegisterBackend(tc.name, tc.run)
		})
	}
}
