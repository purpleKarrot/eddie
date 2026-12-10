// Package eddie executes commands in caller-selected environments.
package eddie

import (
	"context"
	"fmt"
	"io"
	"sync"
)

var (
	backendMu sync.RWMutex
	backends  = make(map[string]BackendFunc)
)

// BackendFunc executes a command in the environment provided by a backend.
type BackendFunc func(context.Context, *Cmd) error

// RegisterBackend registers a backend under a nonempty name. Backend packages
// call it during initialization. It panics for an empty name, a nil function or
// a name that is already registered.
func RegisterBackend(name string, run BackendFunc) {
	if name == "" || run == nil {
		panic("eddie: a backend requires a name and a function")
	}
	backendMu.Lock()
	defer backendMu.Unlock()
	if _, exists := backends[name]; exists {
		panic(fmt.Sprintf("eddie: backend %q is already registered", name))
	}
	backends[name] = run
}

// Cmd specifies a command and its execution environment. Finish each Run
// before reusing or modifying the Cmd.
//
// See the selected backend's documentation for its guarantees and field semantics.
type Cmd struct {
	// Backend names the registered backend to use.
	Backend string
	// Image identifies an execution image provisioned by the operator.
	Image string
	// Args starts with a nonempty executable name, followed by literal arguments.
	// Execution behavior for arguments containing invalid UTF-8 is unspecified.
	Args []string
	// Dir is the working directory. An empty value uses the backend default.
	Dir string
	// Env lists environment entries in the format accepted by the backend.
	Env []string
	// Mounts grants live access to selected host directories.
	Mounts []Mount
	// Network selects networking for the execution environment.
	Network string
	// CPUs is the requested number of guest virtual CPUs. Zero uses the backend default.
	CPUs int
	// MemoryMiB is the requested guest memory capacity in mebibytes. Zero uses the backend default.
	MemoryMiB int

	// Stdout receives standard output. Nil discards it.
	Stdout io.Writer
	// Stderr receives the command's standard error and any runtime diagnostics
	// carried on the same stream. Nil discards it.
	Stderr io.Writer
}

// Mount describes live access to a host directory from a guest. The caller
// authorizes the directory and its contents and keeps the source and its
// ancestry stable throughout execution. Both paths must be representable by
// the backend.
type Mount struct {
	// HostPath is the absolute path of the host directory.
	HostPath string
	// GuestPath is the absolute destination path in the guest.
	GuestPath string
	// Writable grants write access. The default is host-enforced read-only
	// access. Writes to writable mounts persist even after failure or cancellation.
	Writable bool
}

// Run executes the command with its registered backend and returns the backend's
// result. An empty or unregistered backend name returns an error.
func (c *Cmd) Run(ctx context.Context) error {
	backendMu.RLock()
	run := backends[c.Backend]
	backendMu.RUnlock()
	if run == nil {
		return fmt.Errorf("unregistered backend %q", c.Backend)
	}
	return run(ctx, c)
}
