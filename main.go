package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// version is overridden at build time with -ldflags "-X main.version=...".
var version = "dev"

const defaultKarabinerCLI = "/Library/Application Support/org.pqrs/Karabiner-Elements/bin/karabiner_cli"

func logf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s %s\n", time.Now().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

// deviceFlags collects repeated --device values.
type deviceFlags []string

func (d *deviceFlags) String() string { return strings.Join(*d, ",") }

func (d *deviceFlags) Set(v string) error {
	id, err := ParseDeviceSpec(v)
	if err != nil {
		return err
	}
	*d = append(*d, id)
	return nil
}

type options struct {
	externalProfile string
	builtinProfile  string
	devices         deviceFlags
	karabinerCLI    string
	debounce        time.Duration
	settle          time.Duration
	switchOnStartup bool
	guardMax        int
	guardWindow     time.Duration
	guardPause      time.Duration
	lockFile        string
}

// ------------------------------------------------------------------- CLI

const usageText = `karabiner-profile-manager - switch Karabiner profiles and manage their source of truth

usage:
  karabiner-profile-manager watch    [flags]   run as a daemon
  karabiner-profile-manager once     [flags]   evaluate once, switch, exit
  karabiner-profile-manager list               list keyboards, exit
  karabiner-profile-manager init     [flags]   bootstrap the source files from karabiner.json
  karabiner-profile-manager apply    [flags]   compose the source files into karabiner.json
  karabiner-profile-manager capture  [flags]   extract the source files back out of karabiner.json
  karabiner-profile-manager version

run "karabiner-profile-manager <subcommand> --help" for the flags of a subcommand.
`

func printUsage(w io.Writer) { fmt.Fprint(w, usageText) }

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

func run(args []string, out, errOut io.Writer) int {
	if len(args) == 0 {
		printUsage(errOut)
		return exitUsage
	}
	cmd, rest := args[0], args[1:]
	switch cmd {
	case "help", "-h", "--help":
		printUsage(out)
		return exitOK
	case "version", "--version":
		fmt.Fprintln(out, version)
		return exitOK
	case "list":
		return runListCmd(rest, out, errOut)
	case "watch", "once":
		return runSwitchCmd(cmd, rest, errOut)
	case "init", "apply", "capture":
		return runConfigCmd(cmd, rest, out, errOut)
	default:
		fmt.Fprintf(errOut, "unknown subcommand %q\n", cmd)
		printUsage(errOut)
		return exitUsage
	}
}

// newFlagSet returns a FlagSet that reports errors instead of exiting, so
// every failure path funnels through a single exit code.
func newFlagSet(name string, errOut io.Writer) *flag.FlagSet {
	fs := flag.NewFlagSet("karabiner-profile-manager "+name, flag.ContinueOnError)
	fs.SetOutput(errOut)
	return fs
}

func runListCmd(args []string, out, errOut io.Writer) int {
	fs := newFlagSet("list", errOut)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "list takes no arguments\n")
		return exitUsage
	}
	if err := runList(out); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	return exitOK
}

func runSwitchCmd(cmd string, args []string, errOut io.Writer) int {
	var o options
	fs := newFlagSet(cmd, errOut)
	fs.StringVar(&o.externalProfile, "external-profile", "", "Profile when a matched external keyboard is present (REQUIRED)")
	fs.StringVar(&o.builtinProfile, "builtin-profile", "", "Profile when it is absent (REQUIRED)")
	fs.Var(&o.devices, "device", "Target device as \"vendor:product\" in DECIMAL. Repeatable. REQUIRED (at least one).")
	fs.StringVar(&o.karabinerCLI, "karabiner-cli", defaultKarabinerCLI, "Path to karabiner_cli")
	fs.DurationVar(&o.debounce, "debounce", time.Second, "Device state must hold this long before acting")
	fs.DurationVar(&o.settle, "settle", 3*time.Second, "Ignore device events for this long after switching")
	fs.BoolVar(&o.switchOnStartup, "switch-on-startup", true, "Match current state once at startup")
	fs.IntVar(&o.guardMax, "guard-max", 5, "Pause if more than this many switches occur in --guard-window")
	fs.DurationVar(&o.guardWindow, "guard-window", time.Minute, "Guard observation window")
	fs.DurationVar(&o.guardPause, "guard-pause", 5*time.Minute, "How long to pause when the guard trips")
	if cmd == "watch" {
		fs.StringVar(&o.lockFile, "lock-file", defaultLockFile(), "Lock file guaranteeing only one watch runs at a time")
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	var missing []string
	if o.externalProfile == "" {
		missing = append(missing, "--external-profile")
	}
	if o.builtinProfile == "" {
		missing = append(missing, "--builtin-profile")
	}
	if len(o.devices) == 0 {
		missing = append(missing, "--device")
	}
	if len(missing) > 0 {
		fmt.Fprintf(errOut, "missing required flag(s): %s\n", strings.Join(missing, ", "))
		fs.Usage()
		return exitUsage
	}

	allow, err := NewAllowlist(o.devices)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return exitUsage
	}
	sw := &switcher{path: o.karabinerCLI}
	if cmd == "once" {
		return runOnce(&o, allow, sw)
	}

	// Take the single-instance lock before anything observes devices or
	// touches the active profile, so a refused start changes nothing.
	lock, err := acquireWatchLock(o.lockFile)
	if err != nil {
		var held *lockHeldError
		if errors.As(err, &held) {
			fmt.Fprintln(errOut, held.Message())
			return exitLocked
		}
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	defer lock.Release()

	return runDaemon(&o, allow, sw)
}

func runConfigCmd(cmd string, args []string, out, errOut io.Writer) int {
	o := &configOptions{out: out, errOut: errOut}
	dir := defaultConfigDir()
	fs := newFlagSet(cmd, errOut)
	fs.StringVar(&o.commonPath, "common", filepath.Join(dir, "profile-common.json"), "Path to profile-common.json")
	fs.StringVar(&o.profilesPath, "profiles", filepath.Join(dir, "profiles.json"), "Path to profiles.json")
	fs.StringVar(&o.karabinerPath, "karabiner", defaultKarabinerPath(), "Path to karabiner.json")
	fs.BoolVar(&o.dryRun, "dry-run", false, "Print what would change and write nothing")
	if cmd != "capture" {
		fs.BoolVar(&o.force, "force", false, forceHelp(cmd))
	}
	if cmd == "init" {
		fs.StringVar(&o.fromProfile, "from-profile", "", "Profile whose common body is authoritative")
	}
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "%s takes no arguments\n", cmd)
		return exitUsage
	}
	switch cmd {
	case "init":
		return runInit(o)
	case "apply":
		return runApply(o)
	default:
		return runCapture(o)
	}
}

func forceHelp(cmd string) string {
	if cmd == "init" {
		return "Overwrite existing source files"
	}
	return "Discard local changes made in karabiner.json"
}

// ----------------------------------------------------------------- list

func runList(out io.Writer) error {
	devices, err := Enumerate()
	if err != nil {
		return err
	}
	keyboards := Keyboards(devices)
	for _, d := range keyboards {
		_, reason := d.Classify()
		transport := d.Transport
		if transport == "" {
			transport = "-"
		}
		fmt.Fprintf(out, "%-12s%-34s%-11s%s\n", d.ID(), truncate(d.Product, 33), transport, reason)
	}
	candidates := Candidates(keyboards)
	fmt.Fprintln(out)
	if len(candidates) == 0 {
		fmt.Fprintln(out, "no external keyboard candidates found")
		return nil
	}
	var b strings.Builder
	for _, d := range candidates {
		if b.Len() > 0 {
			b.WriteString(" ")
		}
		fmt.Fprintf(&b, "--device %s", d.ID())
	}
	// Wireless receivers, tablet remotes and the like enumerate as
	// keyboards, so pasting the whole line verbatim causes spurious
	// switching. Say so before printing it.
	fmt.Fprintln(out, "warning: this lists every candidate, including receivers and remotes that merely")
	fmt.Fprintln(out, "         enumerate as keyboards. Keep only the keyboards you actually type on.")
	fmt.Fprintln(out, b.String())
	return nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 3 {
		return s[:max]
	}
	return s[:max-3] + "..."
}

// ------------------------------------------------------------- switching

var errCLIMissing = errors.New("karabiner_cli not found")

type switcher struct {
	path string
}

func (s *switcher) current() (string, error) {
	out, err := exec.Command(s.path, "--show-current-profile-name").Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// ensure selects profile unless it is already active. It reports whether a
// switch was actually issued.
func (s *switcher) ensure(profile string) (bool, error) {
	if _, err := os.Stat(s.path); err != nil {
		return false, errCLIMissing
	}
	if cur, err := s.current(); err == nil && cur == profile {
		return false, nil
	}
	out, err := exec.Command(s.path, "--select-profile", profile).CombinedOutput()
	if err != nil {
		return false, fmt.Errorf("karabiner_cli --select-profile %q: %v: %s", profile, err, strings.TrimSpace(string(out)))
	}
	return true, nil
}

func (o *options) profileFor(a Action, present bool) string {
	switch a {
	case ActionExternal:
		return o.externalProfile
	case ActionBuiltin:
		return o.builtinProfile
	}
	if present {
		return o.externalProfile
	}
	return o.builtinProfile
}

// ------------------------------------------------------------------ once

func runOnce(o *options, allow Allowlist, sw *switcher) int {
	devices, err := Enumerate()
	if err != nil {
		logf("error: %v", err)
		return exitError
	}
	present := allow.Present(devices)
	profile := o.profileFor(ActionNone, present)
	switched, err := sw.ensure(profile)
	switch {
	case errors.Is(err, errCLIMissing):
		logf("error: karabiner_cli not found at %q", o.karabinerCLI)
		return exitError
	case err != nil:
		logf("error: %v", err)
		return exitOK
	}
	if switched {
		logf("switched to profile %q (external keyboard present=%t)", profile, present)
	} else {
		logf("profile %q already active (external keyboard present=%t)", profile, present)
	}
	return exitOK
}

// ---------------------------------------------------------------- daemon

func runDaemon(o *options, allow Allowlist, sw *switcher) int {
	events, err := StartWatcher()
	if err != nil {
		logf("error: %v", err)
		return exitError
	}

	machine := NewMachine(Config{
		Debounce:        o.debounce,
		Settle:          o.settle,
		GuardMax:        o.guardMax,
		GuardWindow:     o.guardWindow,
		GuardPause:      o.guardPause,
		SwitchOnStartup: o.switchOnStartup,
	}, SystemClock)

	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGINT, syscall.SIGTERM)

	present := false
	if devices, err := Enumerate(); err == nil {
		present = allow.Present(devices)
	} else {
		logf("error: %v", err)
	}
	logf("started: watching %s, external keyboard present=%t", strings.Join(allow.Sorted(), " "), present)

	var resyncUntil time.Time
	apply := func(res Result) {
		if res.GuardTripped {
			logf("error: guard tripped (more than %d switches in %s); switching paused until %s",
				o.guardMax, o.guardWindow, res.GuardPausedUntil.Format(time.RFC3339))
		}
		if res.Action == ActionNone {
			return
		}
		profile := o.profileFor(res.Action, false)
		switched, err := sw.ensure(profile)
		switch {
		case errors.Is(err, errCLIMissing):
			logf("error: karabiner_cli not found at %q; will retry on the next change", o.karabinerCLI)
		case err != nil:
			logf("error: %v", err)
		case switched:
			logf("switched to profile %q", profile)
		default:
			logf("profile %q already active, nothing to do", profile)
		}
		// Karabiner rebuilds its virtual keyboard after a switch, so make
		// sure we take a fresh look once the settle window is over.
		resyncUntil = time.Now().Add(o.settle + 2*time.Second)
	}

	apply(machine.Start(present))

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	dirty := false
	for {
		select {
		case <-sigs:
			logf("shutting down")
			return exitOK
		case <-events:
			dirty = true
		case <-ticker.C:
		}
		if dirty || time.Now().Before(resyncUntil) {
			devices, err := Enumerate()
			if err != nil {
				logf("error: %v", err)
			} else {
				present = allow.Present(devices)
			}
			dirty = false
		}
		apply(machine.Observe(present))
	}
}
