package podman

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"chorse.dev/eddie"
)

func TestRunArgsGuestSizing(t *testing.T) {
	for _, tc := range []struct {
		name      string
		cpus      int
		memoryMiB int
		want      []string
	}{
		{"backend defaults", 0, 0, nil},
		{"CPUs only", 17, 0, []string{"--annotation=krun.cpus=17"}},
		{"memory only", 0, 128, []string{"--annotation=krun.ram_mib=128"}},
		{"CPUs and memory", 2, 512, []string{"--annotation=krun.cpus=2", "--annotation=krun.ram_mib=512"}},
		{"negative CPUs", -1, 512, []string{"--annotation=krun.cpus=-1", "--annotation=krun.ram_mib=512"}},
		{"negative memory", 2, -1, []string{"--annotation=krun.cpus=2", "--annotation=krun.ram_mib=-1"}},
		{"signed int bounds", math.MinInt, math.MaxInt, []string{
			"--annotation=krun.cpus=" + strconv.Itoa(math.MinInt),
			"--annotation=krun.ram_mib=" + strconv.Itoa(math.MaxInt),
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &eddie.Cmd{Image: "alpine:latest", Args: []string{"true"}, CPUs: tc.cpus, MemoryMiB: tc.memoryMiB}
			args := runArgs(cmd, "execution")
			var annotations []string
			for _, arg := range args {
				flag, _, _ := strings.Cut(arg, "=")
				switch flag {
				case "--annotation":
					annotations = append(annotations, arg)
				case "--cpus", "--memory":
					t.Errorf("guest sizing set a host limit: %q", arg)
				}
			}
			if !slices.Equal(annotations, tc.want) {
				t.Errorf("sizing annotations = %q, want %q", annotations, tc.want)
			}
		})
	}
}

func TestRunArgs(t *testing.T) {
	cmd := &eddie.Cmd{
		Image: "name:tag", Args: []string{"echo", "", "$HOME"}, Dir: "/tmp",
		Env: []string{"SPECIAL=literal, value=$HOME", "EMPTY=", "BARE"},
		Mounts: []eddie.Mount{
			{HostPath: "/data,source", GuestPath: "/guest"},
			{HostPath: "/checkout", GuestPath: "/work", Writable: true},
		},
	}
	args := runArgs(cmd, "execution")
	for _, flag := range []string{
		"run", "--rm", "--pull=never", "--runtime=krun",
		"--userns=host", "--image-volume=ignore", "--env-host=false", "--http-proxy=false",
		"--interactive=false", "--tty=false", "--name=execution",
		"--workdir=/tmp",
	} {
		if !slices.Contains(args, flag) {
			t.Errorf("missing %s in %q", flag, args)
		}
	}
	if !slices.Equal(args[len(args)-2:], []string{"--", cmd.Image}) {
		t.Fatalf("args = %q, want image as sole positional argument", args)
	}
	var entrypoint []string
	var mounts [][]string
	var env []string
	for _, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--env="); ok {
			env = append(env, value)
		}
		if value, ok := strings.CutPrefix(arg, "--entrypoint="); ok {
			if err := json.Unmarshal([]byte(value), &entrypoint); err != nil {
				t.Fatal(err)
			}
		}
		if value, ok := strings.CutPrefix(arg, "--mount="); ok {
			fields, err := csv.NewReader(strings.NewReader(value)).Read()
			if err != nil {
				t.Fatal(err)
			}
			mounts = append(mounts, fields)
		}
	}
	if !slices.Equal(entrypoint, cmd.Args) {
		t.Errorf("entrypoint = %q, want %q", entrypoint, cmd.Args)
	}
	if want := []string{"SPECIAL=literal, value=$HOME", "EMPTY=", "BARE="}; !slices.Equal(env, want) {
		t.Errorf("environment = %q, want %q", env, want)
	}
	wantMounts := [][]string{
		{"type=bind", "src=/data,source", "target=/guest", "bind-nonrecursive", "bind-propagation=private", "ro", "nodev", "nosuid"},
		{"type=bind", "src=/checkout", "target=/work", "bind-nonrecursive", "bind-propagation=private", "rw", "nodev", "nosuid"},
	}
	if !reflect.DeepEqual(mounts, wantMounts) {
		t.Errorf("mounts = %v, want %v", mounts, wantMounts)
	}
}

func TestRunArgsNetwork(t *testing.T) {
	for _, network := range []string{"", "none", "build-net", "host", "build-net:alias=worker,alias=peer"} {
		cmd := &eddie.Cmd{Image: "alpine:latest", Args: []string{"true"}, Network: network}
		args := runArgs(cmd, "execution")
		var got, want []string
		for _, arg := range args {
			flag, _, _ := strings.Cut(arg, "=")
			if flag == "--network" {
				got = append(got, arg)
			}
		}
		if network != "" {
			want = []string{"--network=" + network}
		}
		if !slices.Equal(got, want) {
			t.Errorf("network flags for %q = %q, want %q", network, got, want)
		}
	}
}

func TestRunUsesPodmanAutoRemovalWithoutCancellation(t *testing.T) {
	for _, tc := range []struct {
		name     string
		exitCode int
	}{
		{"success", 0},
		{"execution failed", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fakePodman(t, `
case "$2" in
run) printf 'workload'; exit `+strconv.Itoa(tc.exitCode)+` ;;
esac
exit 99
`)
			var stdout bytes.Buffer
			err := run(t.Context(), "execution", []string{"run"}, &stdout, nil)
			if stdout.String() != "workload" {
				t.Errorf("stdout = %q", &stdout)
			}
			if tc.exitCode == 0 {
				if err != nil {
					t.Errorf("Run returned %v, want nil", err)
				}
			} else if exitErr, ok := err.(*exec.ExitError); !ok || exitErr.ExitCode() != tc.exitCode {
				t.Errorf("Run returned %v, want the original exit error with status %d", err, tc.exitCode)
			}
		})
	}
}

func TestRunPreservesCleanupErrorAfterCancellation(t *testing.T) {
	fakePodman(t, `
case "$2" in
run) printf 'workload'; exec sleep 10 ;;
rm) printf 'removal diagnostic' >&2; exit 1 ;;
esac
`)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	err := run(ctx, "execution", []string{"run"}, outputWriter(func(p []byte) (int, error) {
		cancel()
		return len(p), nil
	}), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Run returned %v, want cancellation", err)
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if ok {
		for _, cause := range joined.Unwrap() {
			if exitErr, ok := cause.(*exec.ExitError); ok && string(exitErr.Stderr) == "removal diagnostic" {
				return
			}
		}
	}
	t.Errorf("Run returned %v, want the cleanup error", err)
}

type outputWriter func([]byte) (int, error)

func (write outputWriter) Write(p []byte) (int, error) {
	return write(p)
}

func fakePodman(t *testing.T, body string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "podman"), []byte("#!/bin/sh\n"+body), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

const alpine = "docker.io/library/alpine:latest"

func requireKrun(t *testing.T) {
	t.Helper()
	if _, ok := os.LookupEnv("EDDIE_TEST_KRUN"); !ok {
		t.Skip("requires a Podman/krun host")
	}
}

func TestKrunRunsLiteralCommand(t *testing.T) {
	requireKrun(t)
	t.Setenv("EDDIE_TEST_EMPTY", "host-only value")
	bootID, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		t.Fatal(err)
	}
	checks := []struct{ description, command string }{
		{"argument count", `test "$#" = 2`},
		{"literal argument", `test "$1" = 'literal $HOME; * --flag'`},
		{"empty argument", `test -z "$2"`},
		{"working directory", `test "$(pwd -P)" = /tmp`},
		{"environment value", `test "$EXPECTED" = 'literal environment value'`},
		{"bare environment name sets an empty value", `test "${EDDIE_TEST_EMPTY+x}" = x && test -z "$EDDIE_TEST_EMPTY"`},
		{"image PATH override", `test "$PATH" = /sbin:/bin:/usr/bin`},
		{"separate guest boot ID", `boot_id=$(cat /proc/sys/kernel/random/boot_id) && test -n "$boot_id" && test "$boot_id" != "$HOST_BOOT_ID"`},
	}
	var script strings.Builder
	for _, check := range checks {
		fmt.Fprintf(&script, "%s || { printf '%%s\\n' %q >&2; exit 1; }\n", check.command, check.description)
	}

	const argument = "literal $HOME; * --flag"
	var stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine,
		Args:    []string{"/bin/sh", "-ec", script.String(), "eddie", argument, ""},
		Env: []string{
			"EXPECTED=literal environment value",
			"HOST_BOOT_ID=" + strings.TrimSpace(string(bootID)),
			"PATH=/sbin:/bin:/usr/bin",
			"EDDIE_TEST_EMPTY",
		},
		Dir:    "/tmp",
		Stdout: io.Discard,
		Stderr: &stderr,
	}
	if err := cmd.Run(t.Context()); err != nil {
		t.Fatalf("Run returned %v, stderr = %q", err, &stderr)
	}
}

func TestKrunDiscardsWritableState(t *testing.T) {
	requireKrun(t)
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine, Args: []string{"/bin/touch", "/tmp/eddie-run-marker"},
		Mounts: []eddie.Mount{krunCleanupMount(t)},
	}
	if err := cmd.Run(t.Context()); err != nil {
		t.Fatalf("first Run: %v", err)
	}
	cmd.Args = []string{"/bin/sh", "-ec", `test ! -e /tmp/eddie-run-marker`}
	if err := cmd.Run(t.Context()); err != nil {
		t.Fatalf("second Run: %v", err)
	}
}

func TestKrunNetworkConnectivity(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	name := "eddie-test-" + strings.ToLower(rand.Text())
	krunPodman(t, ctx, "network", "create", "--internal", "--", name)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		krunPodman(t, ctx, "network", "rm", "--", name)
	})

	ready := make(chan struct{})
	markReady := sync.OnceFunc(func() { close(ready) })
	var stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   "docker.io/library/python:3-alpine", Network: name,
		Args: []string{"python3", "-c", `
from http.server import HTTPServer, SimpleHTTPRequestHandler
from pathlib import Path
import os

os.chdir("/tmp")
Path("eddie-network.txt").write_text("reachable\n")
with HTTPServer(("0.0.0.0", 8080), SimpleHTTPRequestHandler) as server:
    print("ready", flush=True)
    server.serve_forever()
`},
		Stdout: outputWriter(func(p []byte) (int, error) {
			markReady()
			return len(p), nil
		}),
		Stderr: &stderr,
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run(ctx)
	}()
	defer func() {
		if done == nil {
			return
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run error = %v after cancellation, stderr = %q", err, &stderr)
			}
		case <-time.After(time.Minute):
			t.Error("Run did not finish after cancellation")
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done = nil
		t.Fatalf("Run returned before the guest was ready: %v, stderr = %q", err, &stderr)
	case <-ctx.Done():
		t.Fatal("guest did not reach readiness")
	}
	ids := krunContainerIDs(t, ctx, "network="+name)
	if len(ids) != 1 {
		t.Fatalf("expected one running container, got %v", ids)
	}
	var container struct {
		NetworkSettings struct {
			Networks map[string]struct{ IPAddress string }
		}
	}
	inspectKrunContainer(t, ctx, ids[0], &container)
	networks := container.NetworkSettings.Networks
	if len(networks) != 1 || networks[name].IPAddress == "" {
		t.Fatalf("expected an IP address on %q, got %v", name, networks)
	}
	endpoint := "http://" + net.JoinHostPort(networks[name].IPAddress, "8080") + "/eddie-network.txt"
	for _, tc := range []struct {
		name, network string
		wantError     bool
		wantOutput    string
	}{
		{"named network", name, false, "reachable\n"},
		{"disabled", "none", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			cmd := eddie.Cmd{
				Backend: "podman",
				Image:   alpine, Network: tc.network,
				Args:   []string{"/bin/busybox", "wget", "-Y", "off", "-T", "2", "-O", "-", endpoint},
				Stdout: &stdout, Stderr: &stderr,
			}
			if err := cmd.Run(ctx); (err != nil) != tc.wantError || stdout.String() != tc.wantOutput {
				t.Fatalf("Run returned %v, stdout = %q, stderr = %q", err, &stdout, &stderr)
			}
		})
	}
}

func TestKrunNetworkError(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	name := "eddie-missing-" + strings.ToLower(rand.Text())
	cmd := eddie.Cmd{Backend: "podman", Image: alpine, Args: []string{"/bin/true"}, Network: name}
	if err := cmd.Run(ctx); err == nil {
		t.Fatalf("Run succeeded with missing network %q", name)
	}
}

func TestKrunGuestSizing(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	mount := krunCleanupMount(t)
	ready := make(chan struct{})
	markReady := sync.OnceFunc(func() { close(ready) })
	var stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine, CPUs: 2, MemoryMiB: 512,
		Args:   []string{"/bin/sh", "-ec", "printf ready; exec sleep 120"},
		Mounts: []eddie.Mount{mount},
		Stdout: outputWriter(func(p []byte) (int, error) {
			markReady()
			return len(p), nil
		}),
		Stderr: &stderr,
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Run(ctx) }()
	defer func() {
		cancel()
		if done == nil {
			return
		}
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Errorf("Run returned %v after cancellation, stderr = %q", err, &stderr)
			}
		case <-time.After(time.Minute):
			t.Error("Run did not finish after cancellation")
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done = nil
		t.Fatalf("Run returned before the guest was ready: %v, stderr = %q", err, &stderr)
	case <-ctx.Done():
		t.Fatal("guest did not reach readiness")
	}
	ids := krunContainerIDs(t, ctx, "volume="+mount.GuestPath)
	if len(ids) != 1 {
		t.Fatalf("expected one container, got %v", ids)
	}
	var container struct {
		HostConfig struct{ Annotations map[string]string }
	}
	inspectKrunContainer(t, ctx, ids[0], &container)
	for key, want := range map[string]string{"krun.cpus": "2", "krun.ram_mib": "512"} {
		if got := container.HostConfig.Annotations[key]; got != want {
			t.Errorf("Podman reported %s = %q, want %q", key, got, want)
		}
	}
}

func TestKrunLiveMounts(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()

	parent, child := t.TempDir(), t.TempDir()
	input := filepath.Join(parent, "input")
	if err := os.WriteFile(input, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(parent, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("nested", filepath.Join(parent, "link")); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(input)
	if err != nil {
		t.Fatal(err)
	}

	var stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine,
		Args: []string{"/bin/sh", "-ec", `
test "$(cat /eddie-rw/input)" = original || exit 10
test "$(cat /eddie-ro/input)" = original || exit 11
test "$(stat -c '%u:%g' /eddie-ro/input)" = 0:0 || exit 12
if (printf unexpected > /eddie-ro/input) 2>/dev/null; then exit 13; fi
printf writable > /eddie-rw/result || exit 14
test "$(cat /eddie-ro/result)" = writable || exit 15
test -L /eddie-ro/link || exit 16
printf nested > /eddie-ro/link/result || exit 17
test "$(cat /eddie-ro/nested/result)" = nested || exit 18
`},
		Mounts: []eddie.Mount{
			{HostPath: parent, GuestPath: "/eddie-ro"},
			{HostPath: parent, GuestPath: "/eddie-rw", Writable: true},
			{HostPath: child, GuestPath: "/eddie-ro/link", Writable: true},
		},
		Stderr: &stderr,
	}
	if err := cmd.Run(ctx); err != nil {
		t.Fatalf("Run returned %v, stderr = %q", err, &stderr)
	}
	cmd.Args = []string{"/bin/sh", "-ec", "printf failed > /eddie-rw/failed; exit 1"}
	if err := cmd.Run(ctx); err == nil {
		t.Fatal("Run succeeded after guest failure")
	}
	checkHostFile(t, filepath.Join(parent, "failed"), "failed")
	checkHostFile(t, input, "original")
	checkHostFile(t, filepath.Join(parent, "result"), "writable")
	checkHostFile(t, filepath.Join(child, "result"), "nested")
	after, err := os.Stat(input)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || after.Mode() != before.Mode() {
		t.Fatalf("the original mounted file changed identity or mode")
	}
	file, err := os.OpenFile(input, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestKrunMountFlagsAndCancellation(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	writable := krunCleanupMount(t)
	writable.Writable = true
	source := writable.HostPath
	ready := make(chan struct{})
	markReady := sync.OnceFunc(func() { close(ready) })
	var stdout, stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine,
		Args:    []string{"/bin/sh", "-ec", `printf live > "$1/result"; printf 'ready\n'; exec sleep 120`, "eddie", writable.GuestPath},
		Mounts: []eddie.Mount{
			{HostPath: source, GuestPath: "/eddie-ro"},
			writable,
		},
		Stdout: outputWriter(func(p []byte) (int, error) {
			n, err := stdout.Write(p)
			if bytes.Contains(stdout.Bytes(), []byte("ready\n")) {
				markReady()
			}
			return n, err
		}),
		Stderr: &stderr,
	}
	done := make(chan error, 1)
	go func() {
		done <- cmd.Run(ctx)
	}()
	defer func() {
		if done != nil {
			cancel()
			select {
			case <-done:
			case <-time.After(time.Minute):
				t.Error("Run did not finish after cancellation")
			}
		}
	}()
	select {
	case <-ready:
	case err := <-done:
		done = nil
		t.Fatalf("Run returned before the guest was ready: %v; stderr = %q", err, &stderr)
	case <-ctx.Done():
		t.Fatal("guest did not reach readiness")
	}
	ids := krunContainerIDs(t, ctx, "volume="+writable.GuestPath)
	if len(ids) != 1 {
		t.Fatalf("expected one running container, got %v", ids)
	}
	var container struct{ State struct{ PID int } }
	inspectKrunContainer(t, ctx, ids[0], &container)
	if container.State.PID <= 0 {
		t.Fatal("Podman did not report a host PID")
	}
	mountinfo, err := os.ReadFile(fmt.Sprintf("/proc/%d/mountinfo", container.State.PID))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"/eddie-ro": "ro", writable.GuestPath: "rw"}
	for line := range strings.SplitSeq(string(mountinfo), "\n") {
		beforeSeparator, _, _ := strings.Cut(line, " - ")
		fields := strings.Fields(beforeSeparator)
		if len(fields) < 6 || want[fields[4]] == "" {
			continue
		}
		flags := strings.Split(fields[5], ",")
		if !slices.Contains(flags, want[fields[4]]) ||
			!slices.Contains(flags, "nodev") || !slices.Contains(flags, "nosuid") {
			t.Errorf("unexpected host mount flags: %s", line)
		}
		for _, optional := range fields[6:] {
			if strings.HasPrefix(optional, "shared:") || strings.HasPrefix(optional, "master:") {
				t.Errorf("unexpected host mount propagation: %s", line)
			}
		}
		delete(want, fields[4])
	}
	if len(want) > 0 {
		t.Fatalf("missing host mount flags for %v", want)
	}

	result := filepath.Join(source, "result")
	checkHostFile(t, result, "live")
	cancel()
	select {
	case err := <-done:
		done = nil
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run error = %v, want context.Canceled; stderr = %q", err, &stderr)
		}
	case <-time.After(time.Minute):
		t.Fatal("Run did not finish after cancellation")
	}
	checkHostFile(t, result, "live")
}

func checkHostFile(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != want {
		t.Fatalf("%s = %q, want %q", path, data, want)
	}
}

func TestKrunReplacesImageEntrypoint(t *testing.T) {
	requireKrun(t)
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   "docker.io/alpine/git:latest",
		Args:    []string{"/bin/sh", "-ec", `test "$PWD" = /git && test "$#" = 0`},
	}
	if err := cmd.Run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestKrunFailures(t *testing.T) {
	requireKrun(t)
	for _, tc := range []struct {
		name  string
		image string
		args  []string
	}{
		{"command failed", alpine, []string{"/bin/false"}},
		{"missing executable", alpine, []string{"/eddie-no-such-executable"}},
		{"missing local image", "localhost/eddie-missing-" + strings.ToLower(rand.Text()) + ":latest", []string{"/bin/true"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := eddie.Cmd{Backend: "podman", Image: tc.image, Args: tc.args, Mounts: []eddie.Mount{krunCleanupMount(t)}}
			if err := cmd.Run(t.Context()); err == nil {
				t.Fatal("Run succeeded, want an error")
			}
		})
	}
}

func TestKrunStreamsOutputAndSuppliesEOF(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine,
		Args: []string{"/bin/sh", "-ec", `
input=$(cat)
test -z "$input"
printf 'one\000\377'
printf 'error\000\376\n' >&2
printf 'two\n'
`},
		Stdout: &stdout, Stderr: &stderr,
	}
	if err := cmd.Run(ctx); err != nil || stdout.String() != "one\x00\xfftwo\n" || !strings.Contains(stderr.String(), "error\x00\xfe\n") {
		t.Fatalf("Run returned %v, stdout = %q, stderr = %q", err, &stdout, &stderr)
	}
}

func TestKrunWaitsForBlockedWriterAfterCancellation(t *testing.T) {
	requireKrun(t)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	entered, release := make(chan struct{}), make(chan struct{})
	releaseWriter := sync.OnceFunc(func() { close(release) })
	defer releaseWriter()
	markEntered := sync.OnceFunc(func() { close(entered) })
	mount := krunCleanupMount(t)
	cmd := eddie.Cmd{
		Backend: "podman",
		Image:   alpine,
		Args:    []string{"/bin/sh", "-ec", "printf ready; exec sleep 120"},
		Mounts:  []eddie.Mount{mount},
		Stdout: outputWriter(func(p []byte) (int, error) {
			markEntered()
			<-release
			return len(p), nil
		}),
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Run(ctx) }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("Run returned before reaching the writer: %v", err)
	case <-ctx.Done():
		t.Fatal("command did not reach the writer")
	}
	filter := "volume=" + mount.GuestPath
	if ids := krunContainerIDs(t, ctx, filter); len(ids) != 1 {
		t.Fatalf("expected one running container, got %v", ids)
	}
	cancel()
	select {
	case err := <-done:
		t.Fatalf("Run returned while the writer was blocked: %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	releaseWriter()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Run returned %v, want cancellation", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("Run did not finish after the writer was released")
	}
}

func krunCleanupMount(t *testing.T) eddie.Mount {
	t.Helper()
	mount := eddie.Mount{
		HostPath: t.TempDir(), GuestPath: "/eddie-test-" + rand.Text(),
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if ids := krunContainerIDs(t, ctx, "volume="+mount.GuestPath); len(ids) != 0 {
			t.Errorf("containers still exist after Run: %v", ids)
		}
	})
	return mount
}

func krunContainerIDs(t *testing.T, ctx context.Context, filter string) []string {
	t.Helper()
	data := krunPodman(t, ctx, "ps", "--all", "--no-trunc", "--filter="+filter, "--format={{.ID}}")
	return strings.Fields(string(data))
}

func inspectKrunContainer[T any](t *testing.T, ctx context.Context, id string, target *T) {
	t.Helper()
	data := krunPodman(t, ctx, "container", "inspect", "--", id)
	var containers []T
	if err := json.Unmarshal(data, &containers); err != nil {
		t.Fatal(err)
	}
	if len(containers) != 1 {
		t.Fatalf("Podman returned %d containers for %q", len(containers), id)
	}
	*target = containers[0]
}

func krunPodman(t *testing.T, ctx context.Context, args ...string) []byte {
	t.Helper()
	data, err := exec.CommandContext(ctx, "podman", append([]string{"--remote=false"}, args...)...).Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			t.Fatalf("podman %q: %v, stderr = %q", args, err, exitErr.Stderr)
		}
		t.Fatalf("podman %q: %v", args, err)
	}
	return data
}
