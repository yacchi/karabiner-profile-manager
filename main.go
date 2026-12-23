package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"runtime"
	"runtime/debug"
	"strings"
	"syscall"
	"time"
)

// Build identity, overridden at link time with -ldflags "-X main.<name>=...".
// The defaults deliberately say "unidentified" rather than naming a release:
// a build nobody stamped must not claim to be one, or a bug report sends the
// investigation somewhere it has never been.
//
// commit is the authoritative identity. A version string is hand-maintained
// in flake.nix and drifts from the source it was built from; a commit cannot.
// channel records which path produced the binary - release, nix or source -
// because the same commit can behave differently depending on how it was
// built (the Homebrew amd64 artifact is cross-compiled, for one).
var (
	version = "dev"
	commit  = "unknown"
	channel = "source"
)

// goVersion reports the toolchain the binary was built with. It is read at
// runtime rather than injected, so it cannot go stale.
func goVersion() string {
	if info, ok := debug.ReadBuildInfo(); ok && info.GoVersion != "" {
		return info.GoVersion
	}
	return runtime.Version()
}

// karabinerCLICandidates are the places Karabiner-Elements has shipped
// karabiner_cli, newest first. Karabiner-Elements 17 moved it into the app
// bundle; earlier versions installed it under Application Support. Leaving
// --karabiner-cli unset means "use whichever of these exists", re-checked on
// every switch so an upgrade under a running daemon needs no restart.
var karabinerCLICandidates = []string{
	"/Applications/Karabiner-Elements.app/Contents/Helpers/karabiner_cli",
	"/Library/Application Support/org.pqrs/Karabiner-Elements/bin/karabiner_cli",
}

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
  karabiner-profile-manager config   [flags]   print the effective configuration and where each value came from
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
		fmt.Fprintf(out, "karabiner-profile-manager %s\n", version)
		fmt.Fprintf(out, "commit:  %s\n", commit)
		fmt.Fprintf(out, "channel: %s\n", channel)
		fmt.Fprintf(out, "go:      %s %s/%s\n", goVersion(), runtime.GOOS, runtime.GOARCH)
		return exitOK
	case "list":
		return runListCmd(rest, out, errOut)
	case "watch", "once":
		return runSwitchCmd(cmd, rest, errOut)
	case "init", "apply", "capture":
		return runConfigCmd(cmd, rest, out, errOut)
	case "config":
		return runShowConfig(rest, out, errOut)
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
	var cfgPath string
	fs := newFlagSet(cmd, errOut)
	registerConfigFlag(fs, &cfgPath)
	registerSwitchFlags(fs, &o, cmd == "watch")
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}

	seen := flagsSet(fs)
	fc, err := loadConfigFile(cfgPath, seen["config"])
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	if err := mergeSwitchConfig(&o, fc, seen, sourceOf{}, cfgPath); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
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
		fmt.Fprintf(errOut, "they can also be set in the config file %s (keys \"externalProfile\", \"builtinProfile\", \"devices\")\n", cfgPath)
		fs.Usage()
		return exitUsage
	}

	allow, err := NewAllowlist(o.devices)
	if err != nil {
		fmt.Fprintln(errOut, err)
		return exitUsage
	}
	sw := newSwitcher(o.karabinerCLI)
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
	var cfgPath string
	fs := newFlagSet(cmd, errOut)
	registerConfigFlag(fs, &cfgPath)
	registerPathFlags(fs, o)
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
	seen := flagsSet(fs)
	fc, err := loadConfigFile(cfgPath, seen["config"])
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	if err := mergePathConfig(o, fc, seen, sourceOf{}, cfgPath); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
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

// Limits on running karabiner_cli. It can finish its work and then hang forever
// while exiting (seen with Karabiner-Elements 17.0.0), and the daemon runs it
// from its only loop, so an unbounded wait stops all switching. callTimeout is
// generous because calls right after login legitimately take many seconds.
const (
	cliCallTimeout = 10 * time.Second
	cliRetryPause  = 1 * time.Second
	cliRetryBudget = 60 * time.Second
)

// switcher runs karabiner_cli. path is the user's explicit choice and is used
// as given; when it is empty the first existing candidate is used.
type switcher struct {
	path       string
	candidates []string

	callTimeout time.Duration // limit on one karabiner_cli run
	retryPause  time.Duration // wait between attempts
	retryBudget time.Duration // no new attempt starts after this long
}

func newSwitcher(path string) *switcher {
	return &switcher{
		path:        path,
		candidates:  karabinerCLICandidates,
		callTimeout: cliCallTimeout,
		retryPause:  cliRetryPause,
		retryBudget: cliRetryBudget,
	}
}

// resolve returns the karabiner_cli to run, or errCLIMissing.
func (s *switcher) resolve() (string, error) {
	paths := s.candidates
	if s.path != "" {
		paths = []string{s.path}
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", errCLIMissing
}

// where describes the location(s) looked at, for error messages.
func (s *switcher) where() string {
	if s.path != "" {
		return fmt.Sprintf("%q", s.path)
	}
	quoted := make([]string, len(s.candidates))
	for i, p := range s.candidates {
		quoted[i] = fmt.Sprintf("%q", p)
	}
	return "any of " + strings.Join(quoted, ", ")
}

// runCLI runs karabiner_cli once, killing it after callTimeout. It returns
// stdout; on failure the error carries what was written to stderr.
func (s *switcher) runCLI(path string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), s.callTimeout)
	defer cancel()
	var stdout, stderr strings.Builder
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	// Do not wait on the pipes if something else still holds them open.
	cmd.WaitDelay = 100 * time.Millisecond
	err := cmd.Run()
	if err == nil {
		return strings.TrimSpace(stdout.String()), nil
	}
	name := "karabiner_cli " + strings.Join(args, " ")
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s: no exit within %s, killed", name, s.callTimeout)
	}
	return "", fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(stdout.String()+stderr.String()))
}

// ensure selects profile unless it is already active. It reports whether a
// switch was actually issued.
//
// The state machine reports each transition once, so a failure given up on
// here is not retried until the next physical change. Hence the bounded
// retries. Each one starts by asking for the current profile, because a
// --select-profile that hung while exiting has usually taken effect.
func (s *switcher) ensure(profile string) (bool, error) {
	deadline := time.Now().Add(s.retryBudget)
	issued := false
	for attempt := 1; ; attempt++ {
		path, err := s.resolve()
		if err != nil {
			return false, err
		}
		cur, err := s.runCLI(path, "--show-current-profile-name")
		if err == nil && cur == profile {
			return issued, nil
		}
		if err != nil {
			logf("warning: %v (attempt %d)", err, attempt)
		}
		issued = true
		if _, err = s.runCLI(path, "--select-profile", profile); err == nil {
			return true, nil
		}
		if !time.Now().Add(s.retryPause).Before(deadline) {
			return false, fmt.Errorf("giving up after %d attempts: %w", attempt, err)
		}
		logf("warning: %v (attempt %d), retrying", err, attempt)
		time.Sleep(s.retryPause)
	}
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
		logf("error: karabiner_cli not found at %s", sw.where())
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

// rescanInterval is how often the daemon re-reads the IORegistry even without
// an IOKit notification. Notifications alone can leave a stale answer: the
// enumeration taken at a notification may still see a device that is being
// torn down, and a disconnect just before the lid closes may never be
// delivered. One enumeration costs well under a millisecond, and the loop
// already wakes every 250ms, so this safety net is effectively free.
const rescanInterval = 5 * time.Second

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
			logf("error: karabiner_cli not found at %s; will retry on the next change", sw.where())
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
	lastScan := time.Now()
	for {
		select {
		case <-sigs:
			logf("shutting down")
			return exitOK
		case <-events:
			dirty = true
		case <-ticker.C:
		}
		now := time.Now()
		if dirty || now.Before(resyncUntil) || now.Sub(lastScan) >= rescanInterval {
			devices, err := Enumerate()
			if err != nil {
				logf("error: %v", err)
			} else if p := allow.Present(devices); p != present {
				// Which path noticed the change tells whether IOKit
				// notifications are still being delivered.
				via := "periodic rescan"
				if dirty {
					via = "IOKit notification"
				}
				logf("external keyboard present=%t (was %t, seen by %s)", p, present, via)
				present = p
			}
			dirty = false
			lastScan = now
		}
		apply(machine.Observe(present))
	}
}
