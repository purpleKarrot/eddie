# Agent instructions

Read [ARCHITECTURE.md](ARCHITECTURE.md) before changing the library. Keep changes
within the requested scope. Treat criticism as feedback. When the user raises
a design concern, explain the options and wait for an explicit decision before
changing the design.

## Implementation

- Preserve public contracts and package boundaries. Keep backend-specific
  logic in the backend packages. Add public API or dependencies only as needed
  for the agreed design.
- Reuse standard Go facilities and the selected runtime's mechanisms. Use
  ordinary Go builds and standard runtime configuration. Keep orchestration,
  provisioning, and deployment policy with callers and operators.
- Treat caller preconditions as assumptions. Attempt operations directly and
  delegate runtime checks to dependencies. Check inputs only where needed to
  enforce an Eddie contract or prevent unintended execution.
- Propagate underlying errors unchanged. Create errors for failures Eddie
  detects and translate them only where the public contract requires it.
- Honor the selected backend and isolation settings. Never fall back to
  another backend or weaker settings. Report concrete incompatibilities before
  changing a contract or adding infrastructure.

## Tests

- Keep tests with the corresponding source files. Exercise Eddie's contracts,
  including argument mapping and cleanup, and leave dependency behavior to the
  dependency's tests. Unit tests run without Podman, krun, KVM, images, or
  registry access.
- Gate every real Podman test on the presence of `EDDIE_TEST_KRUN` before
  touching the runtime or setting up fixtures. Use locally provisioned,
  fully qualified published OCI images. Exercise workloads through Eddie's
  API. A provisioned host run must fail on a missing prerequisite or runtime
  error.
- Run `go test ./...` in the agent sandbox with the host gate disabled.
  The user runs host integration tests on a provisioned machine. When
  reporting a pending host check, give the command
  `EDDIE_TEST_KRUN=1 go test -count=1 ./...`.

## Documentation

- Keep the README focused on purpose, requirements, and library use. Keep Go
  doc focused on the API's purpose and caller-visible behavior. Put backend
  design and deployment responsibilities in `ARCHITECTURE.md`.
- Correct inaccuracies and keep documentation consistent with agreed
  contracts. Preserve the README introduction and tagline unless asked to
  change them.
- Report progress and verification in the response. Keep test transcripts
  and change history out of repository documents.
