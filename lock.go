package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Two `watch` instances running at once are not merely wasteful: each one is
// edge-triggered, so each sees the other's profile switches as fresh device
// activity and switches back. Karabiner re-registers its virtual HID keyboard
// on every switch, and since all keyboard input flows through that virtual
// keyboard, a switch loop can leave the machine unable to accept any input at
// all. `watch` therefore holds an exclusive advisory flock for its lifetime.
//
// flock is used deliberately instead of a PID file: the kernel drops the lock
// when the holding process dies, so a crash can never leave behind a stale
// lock that blocks the next start. The PID written into the file is purely
// diagnostic; nothing here treats its contents as authoritative.

// watchLock is a held advisory lock. Release it to let another instance start.
type watchLock struct {
	path string
	file *os.File
}

// Path reports the lock file backing this lock.
func (l *watchLock) Path() string { return l.path }

// Release unlocks and closes the lock file. The file itself is left on disk;
// its presence never blocks a future acquisition.
func (l *watchLock) Release() error {
	if l == nil || l.file == nil {
		return nil
	}
	f := l.file
	l.file = nil
	unlockErr := syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
	closeErr := f.Close()
	if unlockErr != nil {
		return unlockErr
	}
	return closeErr
}

// lockHeldError reports that another process holds the lock.
type lockHeldError struct {
	path string
	pid  int // 0 when the lock file records no readable PID
}

func (e *lockHeldError) Error() string {
	return fmt.Sprintf("lock file %s is held by %s", e.path, e.holder())
}

func (e *lockHeldError) holder() string {
	if e.pid <= 0 {
		return "another process (its PID could not be read from the lock file)"
	}
	return fmt.Sprintf("the process with PID %d", e.pid)
}

// Message is the multi-line explanation printed before exiting with
// exitLocked.
func (e *lockHeldError) Message() string {
	return strings.Join([]string{
		fmt.Sprintf("error: another karabiner-profile-manager watch is already running: lock file %s is held by %s.", e.path, e.holder()),
		"Two watchers fight over the Karabiner profile and can switch it in a loop, which",
		"re-registers Karabiner's virtual keyboard until the machine accepts no input at all.",
		"Stop the running instance first, or point --lock-file somewhere else if you are sure",
		"the other instance manages a different machine state.",
	}, "\n")
}

// defaultLockFile is ~/.local/state/karabiner-profile-manager/watch.lock, or
// the XDG_STATE_HOME equivalent when that variable is set.
func defaultLockFile() string {
	return filepath.Join(defaultStateDir(), "watch.lock")
}

func defaultStateDir() string {
	if dir := os.Getenv("XDG_STATE_HOME"); dir != "" {
		return filepath.Join(dir, "karabiner-profile-manager")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".local", "state", "karabiner-profile-manager")
	}
	return filepath.Join(home, ".local", "state", "karabiner-profile-manager")
}

// acquireWatchLock takes an exclusive, non-blocking advisory lock on path,
// creating the file and its parent directories as needed. When another
// process already holds the lock it returns a *lockHeldError and touches
// nothing.
func acquireWatchLock(path string) (*watchLock, error) {
	if dir := filepath.Dir(path); dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create lock directory %s: %w", dir, err)
		}
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o644)
	if err != nil {
		return nil, fmt.Errorf("open lock file %s: %w", path, err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			held := &lockHeldError{path: path, pid: readLockPID(f)}
			f.Close()
			return nil, held
		}
		f.Close()
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	// Diagnostic only. A failure to record the PID must not stop a watcher
	// that already holds the lock.
	writeLockPID(f)
	return &watchLock{path: path, file: f}, nil
}

// readLockPID returns the PID recorded in the lock file, or 0 when the file
// is empty, unreadable or does not contain a plain number. The contents are
// never authoritative; only the flock is.
func readLockPID(f *os.File) int {
	buf := make([]byte, 64)
	n, err := f.ReadAt(buf, 0)
	if n == 0 && err != nil {
		return 0
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil || pid <= 0 {
		return 0
	}
	return pid
}

func writeLockPID(f *os.File) {
	if err := f.Truncate(0); err != nil {
		return
	}
	if _, err := f.Seek(0, 0); err != nil {
		return
	}
	fmt.Fprintf(f, "%d\n", os.Getpid())
}
