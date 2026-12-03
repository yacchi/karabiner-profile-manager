package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func touch(t *testing.T, p string) {
	t.Helper()
	if err := os.WriteFile(p, nil, 0o755); err != nil {
		t.Fatal(err)
	}
}

// Karabiner-Elements 17 moved karabiner_cli; the auto-detected default must
// find whichever install is present, preferring the newer location.
func TestSwitcherResolvesFirstExistingCandidate(t *testing.T) {
	dir := t.TempDir()
	newer := filepath.Join(dir, "new")
	older := filepath.Join(dir, "old")
	sw := &switcher{candidates: []string{newer, older}}

	if _, err := sw.resolve(); !errors.Is(err, errCLIMissing) {
		t.Fatalf("no install: err = %v, want errCLIMissing", err)
	}
	touch(t, older)
	if got, _ := sw.resolve(); got != older {
		t.Fatalf("only old install: got %q, want %q", got, older)
	}
	touch(t, newer)
	if got, _ := sw.resolve(); got != newer {
		t.Fatalf("both installs: got %q, want %q", got, newer)
	}
}

// An explicit path is the user's choice: never silently fall back.
func TestSwitcherExplicitPathDoesNotFallBack(t *testing.T) {
	dir := t.TempDir()
	fallback := filepath.Join(dir, "fallback")
	touch(t, fallback)
	sw := &switcher{path: filepath.Join(dir, "missing"), candidates: []string{fallback}}
	if _, err := sw.resolve(); !errors.Is(err, errCLIMissing) {
		t.Fatalf("err = %v, want errCLIMissing", err)
	}
}
