# Eddie architecture

## Responsibilities

Eddie runs individual commands in caller-selected environments. The caller
selects a backend and authorizes the capabilities granted to each workload.
Applications own scheduling, concurrent resource allocation, source control,
credentials, application protocols, artifact collection, logs, and deployment.

The operator provisions trusted images, including image-supplied runtime
configuration, and establishes network and host resource policies. For Podman,
the operator provides a maintained Linux host with KVM, user namespaces,
cgroup delegation, and capacity-limited storage. The operator verifies VMM
confinement, host resource enforcement, and network policy on the intended
deployment before admitting untrusted workloads. Control sockets and
control-plane credentials stay outside the workload's reach.

## API and package boundaries

`chorse.dev/eddie` owns `Cmd`, `Mount`, backend registration, and dispatch.
Backend packages import it and register a `BackendFunc` during initialization.
Applications choose available backends through imports and select a backend by
name for each command. Eddie has no default backend or fallback.

`RegisterBackend` panics for an empty name, a nil function, or a duplicate name.
`Run` rejects an empty or unregistered name and passes the original context and
`*Cmd` to the selected backend. It returns that backend's result unchanged.
Backend-specific logic belongs in the backend packages.

The caller supplies a non-nil context, a nonempty executable name in
`Args[0]`, and valid environment variable names. Subsequent arguments are
literal. Behavior for arguments containing invalid UTF-8 is unspecified.
Callers can run distinct commands concurrently and reuse a command after
`Run` returns. Keep its fields stable during execution. Both built-in backends
provide EOF on stdin and discard output for nil writers.

## Native backend

`eddie/native` runs commands with the caller's host access on Linux, Windows,
and macOS. It provides no filesystem, resource, or execution isolation.
Arguments, working directory, environment, streams, cancellation, and errors
follow `os/exec` semantics. A nil `Env` inherits the host environment. A
non-nil `Env` supplies `NAME=value` entries. The native backend ignores
`Image`, `Mounts`, `Network`, `CPUs`, and `MemoryMiB`.

## Podman backend

`eddie/podman` uses the local Podman CLI with the krun runtime under the caller's
account. It supplies the confinement settings for a hardware-isolated Linux
OCI workload. Podman and krun establish the environment. Eddie requests an
unprivileged container with private mount, PID, IPC, UTS, and cgroup namespaces,
dropped capabilities, no-new-privileges, and seccomp. With rootless Podman, it
reuses Podman's user namespace so guest UID and GID 0 map to the calling user's
host UID and GID.

### Command and environment

- `Image` identifies an operator-provisioned image in local Podman storage.
  Eddie uses it as supplied and leaves image acquisition, inspection, and
  management to the operator.
- `Args` replaces the image's entrypoint and command defaults. A shell runs
  only when explicitly requested. An empty `Dir` uses the image's working
  directory.
- `Env` entries override the image environment. A bare name sets an empty value.
  Container environment settings come from the image and caller configuration.
- An empty `Network` uses Podman's configured default. Other values are passed
  as Podman network options, with `none` disabling networking.
- `CPUs` and `MemoryMiB` request guest virtual CPUs and RAM. Zero leaves the
  configured runtime default in effect. Eddie forwards nonzero values
  unchanged as krun sizing annotations, and the runtime determines the
  guest-visible capacity.

### Live mounts

Each mount grants access to an absolute host directory at an absolute guest
path. The caller authorizes the source and its contents, keeps the source and
its ancestry stable throughout execution, and keeps host roots, devices, and
control sockets outside the exports. Guest destinations must leave the
runtime-managed files and filesystems available, including after symlink
resolution.

Podman and krun validate paths and resolve destinations. Paths must fit the
runtime's mount syntax and exclude CRLF sequences. Host sources may overlap.
Nested destinations and destinations reached through symlinks retain runtime
bind-mount semantics. Eddie requests private propagation and prevents the
export of submounts through a host source.

Read-only access is enforced on the host for each individual mount. Writes
through writable mounts are live and persist after failure or cancellation.
Setup and cleanup preserve the caller's access, host ownership, permissions,
ACLs, and security labels.

### Output and cleanup

Commands run without a terminal. Eddie forwards stdout and stderr continuously
with bounded buffering and preserves bytes, stream separation, and per-stream
order. Runtime diagnostics go to stderr. Caller-owned writers stay open and
access to them ends before `Run` returns. Persistent workload logs are disabled.

Each run has disposable private writable storage. Persistence outside writable
live mounts is unspecified. Background processes end with the environment.
Podman handles automatic removal. Cancellation interrupts the Podman subprocess
and triggers explicit removal if it started. Blocked output writes can delay
termination and cleanup. If the caller or host terminates before cleanup,
Podman and the operator handle any remaining containers.

`Run` returns an error when execution or cleanup fails. Underlying errors pass
through without interpretation of exit codes or diagnostics. Explicit removal
errors are preserved alongside execution errors. Context cancellation and
deadlines remain detectable through `errors.Is`.
