package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestAcquireWatchLockWritesPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.lock")
	lock, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("acquireWatchLock: %v", err)
	}
	defer lock.Release()

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read lock file: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatalf("lock file contents %q are not a PID: %v", data, err)
	}
	if pid != os.Getpid() {
		t.Fatalf("lock file PID = %d, want %d", pid, os.Getpid())
	}
}

func TestAcquireWatchLockCreatesParentDirectories(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "deeper", "watch.lock")
	lock, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("acquireWatchLock: %v", err)
	}
	defer lock.Release()
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("stat lock file: %v", err)
	}
}

// flock is per file descriptor, so a second open of the same path in this
// same process must still be refused.
func TestAcquireWatchLockTwiceFails(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.lock")
	first, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("first acquireWatchLock: %v", err)
	}
	defer first.Release()

	second, err := acquireWatchLock(path)
	if err == nil {
		second.Release()
		t.Fatal("second acquireWatchLock succeeded, want it to be refused")
	}
	var held *lockHeldError
	if !errors.As(err, &held) {
		t.Fatalf("error = %v, want *lockHeldError", err)
	}
	if held.path != path {
		t.Fatalf("held.path = %q, want %q", held.path, path)
	}
	if held.pid != os.Getpid() {
		t.Fatalf("held.pid = %d, want %d", held.pid, os.Getpid())
	}
	msg := held.Message()
	if !strings.Contains(msg, path) || !strings.Contains(msg, strconv.Itoa(os.Getpid())) {
		t.Fatalf("message does not name the lock file and PID: %q", msg)
	}
	if !strings.Contains(msg, "already running") {
		t.Fatalf("message does not explain another instance is running: %q", msg)
	}
}

func TestReleasedLockCanBeReacquired(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.lock")
	first, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("first acquireWatchLock: %v", err)
	}
	if err := first.Release(); err != nil {
		t.Fatalf("Release: %v", err)
	}
	second, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("second acquireWatchLock after release: %v", err)
	}
	if err := second.Release(); err != nil {
		t.Fatalf("second Release: %v", err)
	}
}

// The file's contents are diagnostic. Whatever they say, an unheld flock must
// be acquirable - this is precisely the stale-PID-file failure mode flock
// exists to avoid.
func TestLockFileContentsAreNotAuthoritative(t *testing.T) {
	for _, tc := range []struct {
		name     string
		contents string
	}{
		{"garbage", "not a pid at all\n"},
		{"empty", ""},
		{"live pid of this process", strconv.Itoa(os.Getpid()) + "\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "watch.lock")
			if err := os.WriteFile(path, []byte(tc.contents), 0o644); err != nil {
				t.Fatalf("seed lock file: %v", err)
			}
			lock, err := acquireWatchLock(path)
			if err != nil {
				t.Fatalf("acquireWatchLock over %s lock file: %v", tc.name, err)
			}
			if err := lock.Release(); err != nil {
				t.Fatalf("Release: %v", err)
			}
		})
	}
}

func TestLockHeldErrorReportsUnknownPID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "watch.lock")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer f.Close()
	if _, err := f.WriteString("garbage\n"); err != nil {
		t.Fatalf("write: %v", err)
	}
	// Hold the flock without letting acquireWatchLock rewrite the PID.
	held, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("acquireWatchLock: %v", err)
	}
	defer held.Release()
	if err := held.file.Truncate(0); err != nil {
		t.Fatalf("truncate: %v", err)
	}
	if _, err := held.file.WriteAt([]byte("garbage\n"), 0); err != nil {
		t.Fatalf("write garbage: %v", err)
	}

	_, err = acquireWatchLock(path)
	var e *lockHeldError
	if !errors.As(err, &e) {
		t.Fatalf("error = %v, want *lockHeldError", err)
	}
	if e.pid != 0 {
		t.Fatalf("pid = %d, want 0 for an unreadable PID", e.pid)
	}
	if !strings.Contains(e.Message(), "could not be read") {
		t.Fatalf("message should say the PID is unknown: %q", e.Message())
	}
}

// A held lock must make `watch` exit 4 before it observes any device or
// touches the profile. --karabiner-cli points at a path that does not exist,
// so any attempt to switch would be visible as a different failure.
func TestWatchRefusesToStartWhenLockIsHeld(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "watch.lock")
	held, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("acquireWatchLock: %v", err)
	}
	defer held.Release()

	var out, errOut bytes.Buffer
	code := run([]string{
		"watch",
		"--external-profile", "JIS",
		"--builtin-profile", "US",
		"--device", "1452:591",
		"--karabiner-cli", filepath.Join(dir, "stub-karabiner-cli-does-not-exist"),
		"--lock-file", path,
	}, &out, &errOut)
	if code != exitLocked {
		t.Fatalf("exit = %d, want %d\n%s", code, exitLocked, errOut.String())
	}
	if !strings.Contains(errOut.String(), path) {
		t.Fatalf("stderr does not name the lock file: %q", errOut.String())
	}
	if !strings.Contains(errOut.String(), strconv.Itoa(os.Getpid())) {
		t.Fatalf("stderr does not name the holding PID: %q", errOut.String())
	}
}

func TestWatchLockFileFlagHonoursExplicitPath(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "custom", "elsewhere.lock")

	// The default path must be irrelevant: hold it and the explicit path
	// must still be the one that is consulted.
	t.Setenv("XDG_STATE_HOME", filepath.Join(dir, "state"))
	defaultLock, err := acquireWatchLock(defaultLockFile())
	if err != nil {
		t.Fatalf("acquire default lock: %v", err)
	}
	defer defaultLock.Release()

	lock, err := acquireWatchLock(path)
	if err != nil {
		t.Fatalf("acquireWatchLock(%s): %v", path, err)
	}
	defer lock.Release()
	if lock.Path() != path {
		t.Fatalf("Path() = %q, want %q", lock.Path(), path)
	}
}

func TestDefaultLockFileRespectsXDGStateHome(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", "/somewhere/state")
	got := defaultLockFile()
	want := filepath.Join("/somewhere/state", "karabiner-profile-manager", "watch.lock")
	if got != want {
		t.Fatalf("defaultLockFile() = %q, want %q", got, want)
	}

	t.Setenv("XDG_STATE_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available")
	}
	want = filepath.Join(home, ".local", "state", "karabiner-profile-manager", "watch.lock")
	if got := defaultLockFile(); got != want {
		t.Fatalf("defaultLockFile() = %q, want %q", got, want)
	}
}
