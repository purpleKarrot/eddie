# Eddie

*Eddie prepares the environment, lets others perform, and cleans up afterwards.*

Eddie executes commands in caller-selected environments. The Podman backend
provides isolated, disposable execution, so you can run software without
installing its dependencies on the host or granting it unrestricted access to
the host's files and network. The native backend runs commands directly on the
host with the caller's access.

## Backends

- `native` runs installed commands on Linux, Windows, and macOS.
- `podman` runs Linux OCI workloads using the local Podman CLI and krun. It
  needs a Linux host with KVM access, cgroups v2, and suitable images already
  available in Podman's local storage.

Floyd uses Eddie for native and virtualized builders. Jimmy uses it for
isolated application builds.

## Use the library

```sh
go get chorse.dev/eddie
```

Import the backends your application supports and select one by name in
`eddie.Cmd`. Podman commands also need a locally available image.

```go
import (
    "os"

    "chorse.dev/eddie"
    _ "chorse.dev/eddie/podman"
)
```

```go
cmd := eddie.Cmd{
    Backend: "podman",
    Image:   "docker.io/library/alpine:latest",
    Args:    []string{"uname", "-a"},
    Stdout:  os.Stdout,
    Stderr:  os.Stderr,
}
err := cmd.Run(ctx)
```

Import `chorse.dev/eddie/native` for its side effect to enable `native`.
See Go doc for the API and the [architecture](ARCHITECTURE.md) for backend
behavior and deployment responsibilities.
