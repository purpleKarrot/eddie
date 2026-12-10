package native_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"chorse.dev/eddie"
	_ "chorse.dev/eddie/native"
)

const testEnv = "EDDIE_TEST_NATIVE_ENV"

type commandReport struct {
	Args []string
	Dir  string
	Env  string
}

func TestMain(m *testing.M) {
	if len(os.Args) < 2 || os.Args[1] != "--native-test-process" {
		os.Exit(m.Run())
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Fprint(os.Stderr, "diagnostic")
	if err := json.NewEncoder(os.Stdout).Encode(commandReport{os.Args[2:], dir, os.Getenv(testEnv)}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func TestRunNative(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv(testEnv, "inherited")
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	args := []string{"", "with spaces", "$HOME"}
	var stdout, stderr bytes.Buffer
	cmd := eddie.Cmd{
		Backend: "native", Args: append([]string{executable, "--native-test-process"}, args...), Dir: t.TempDir(),
		Env: []string{testEnv + "=explicit=value"}, Stdout: &stdout, Stderr: &stderr,
		Image: "unused image", Mounts: []eddie.Mount{{}}, Network: "unused network",
		CPUs: -1, MemoryMiB: -1,
	}
	if err := cmd.Run(t.Context()); err != nil {
		t.Fatalf("Run returned %v, stderr = %q", err, &stderr)
	}
	var report commandReport
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
		t.Fatalf("decoding stdout %q: %v", &stdout, err)
	}
	if !slices.Equal(report.Args, args) || report.Env != "explicit=value" {
		t.Errorf("child reported args %q and environment value %q, want %q and %q", report.Args, report.Env, args, "explicit=value")
	}
	if stderr.String() != "diagnostic" {
		t.Errorf("stderr = %q, want diagnostic", &stderr)
	}
	gotDir, err := os.Stat(report.Dir)
	if err != nil {
		t.Fatal(err)
	}
	wantDir, err := os.Stat(cmd.Dir)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(gotDir, wantDir) {
		t.Errorf("working directory = %q, want %q", report.Dir, cmd.Dir)
	}
}
