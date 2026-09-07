package main

import (
	"bytes"
	"runtime"
	"strings"
	"testing"
)

// An un-injected build must say it is unidentified rather than claim to be
// something it is not.
func TestBuildIdentityDefaults(t *testing.T) {
	for _, c := range []struct{ name, got, want string }{
		{"version", version, "dev"},
		{"commit", commit, "unknown"},
		{"channel", channel, "source"},
	} {
		if c.got != c.want {
			t.Errorf("default %s = %q, want %q", c.name, c.got, c.want)
		}
	}
}

func TestVersionOutput(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run([]string{"version"}, &out, &errOut); code != exitOK {
		t.Fatalf("version: exit = %d, want %d", code, exitOK)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("version printed %d lines, want 4: %q", len(lines), out.String())
	}
	want := []string{
		"karabiner-profile-manager " + version,
		"commit:  " + commit,
		"channel: " + channel,
	}
	for i, w := range want {
		if lines[i] != w {
			t.Errorf("line %d = %q, want %q", i+1, lines[i], w)
		}
	}
	goLine := lines[3]
	if !strings.HasPrefix(goLine, "go:      ") {
		t.Errorf("go line = %q, want a %q prefix", goLine, "go:      ")
	}
	for _, want := range []string{goVersion(), runtime.GOOS + "/" + runtime.GOARCH} {
		if !strings.Contains(goLine, want) {
			t.Errorf("go line %q does not contain %q", goLine, want)
		}
	}
}
