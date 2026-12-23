package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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

// fakeCLI writes a karabiner_cli stand-in. State lives in files next to it:
// "profile" is the active profile, "selects" gets one line per
// --select-profile. show and sel are the shell bodies of the two subcommands.
func fakeCLI(t *testing.T, show, sel string) (*switcher, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "karabiner_cli")
	script := "#!/bin/sh\ncd '" + dir + "'\ncase \"$1\" in\n" +
		"--show-current-profile-name)\n" + show + "\n;;\n" +
		"--select-profile)\necho x >> selects\n" + sel + "\n;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "profile"), []byte("JIS\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &switcher{
		path:        path,
		callTimeout: 3 * time.Second,
		retryPause:  10 * time.Millisecond,
		retryBudget: 10 * time.Second,
	}, dir
}

func readTrimmed(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// karabiner_cli 17.0.0 can hang while exiting. Every way that can happen must
// still end with the wanted profile selected.
func TestEnsureSurvivesHangingCLI(t *testing.T) {
	const hang = "sleep 30"
	tests := []struct{ name, show, sel, selects string }{
		{"query hangs", "cat profile; " + hang, `echo "$2" > profile`, "x"},
		{"select applies then hangs", "cat profile", `echo "$2" > profile; ` + hang, "x"},
		{"first select hangs without applying", "cat profile",
			`if [ "$(wc -l < selects)" -lt 2 ]; then ` + hang + `; fi; echo "$2" > profile`, "x\nx"},
		{"first select fails", "cat profile",
			`if [ "$(wc -l < selects)" -lt 2 ]; then exit 1; fi; echo "$2" > profile`, "x\nx"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			sw, dir := fakeCLI(t, tt.show, tt.sel)
			switched, err := sw.ensure("US")
			if err != nil || !switched {
				t.Fatalf("ensure = %t, %v; want true, nil", switched, err)
			}
			if got := readTrimmed(t, dir, "profile"); got != "US" {
				t.Errorf("active profile = %q, want US", got)
			}
			if got := readTrimmed(t, dir, "selects"); got != tt.selects {
				t.Errorf("selects = %q, want %q", got, tt.selects)
			}
		})
	}
}

// A CLI that never exits must not block the daemon loop forever.
func TestEnsureGivesUpWithinBudget(t *testing.T) {
	t.Parallel()
	sw, _ := fakeCLI(t, "sleep 30", "sleep 30")
	sw.callTimeout = 200 * time.Millisecond
	sw.retryBudget = 500 * time.Millisecond
	start := time.Now()
	if _, err := sw.ensure("US"); err == nil {
		t.Fatal("ensure succeeded, want an error")
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("ensure took %s", d)
	}
}
