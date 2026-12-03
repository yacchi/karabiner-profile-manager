package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// The config file exists because `brew services start` runs the daemon with
// no arguments at all: without it, `watch` would exit 2 on every launch.
//
// Precedence is: a flag the user actually typed > the config file > the
// built-in default. "Actually typed" is decided by flag.Visit, never by
// comparing against the zero value, so `--switch-on-startup=false` and
// `--guard-max 0` are distinguishable from "not given".

// fileConfig mirrors the flag names in lowerCamelCase. Every key is
// optional, so each field is a pointer: nil means "the file said nothing",
// which is different from "the file said the zero value".
type fileConfig struct {
	ExternalProfile *string      `json:"externalProfile"`
	BuiltinProfile  *string      `json:"builtinProfile"`
	Devices         *[]string    `json:"devices"`
	KarabinerCLI    *string      `json:"karabinerCli"`
	Debounce        *string      `json:"debounce"`
	Settle          *string      `json:"settle"`
	SwitchOnStartup *bool        `json:"switchOnStartup"`
	GuardMax        *json.Number `json:"guardMax"`
	GuardWindow     *string      `json:"guardWindow"`
	GuardPause      *string      `json:"guardPause"`
	LockFile        *string      `json:"lockFile"`
	Common          *string      `json:"common"`
	Profiles        *string      `json:"profiles"`
	Karabiner       *string      `json:"karabiner"`
}

// defaultConfigFile is $XDG_CONFIG_HOME/karabiner-profile-manager/config.json,
// falling back to ~/.config when the variable is unset.
func defaultConfigFile() string {
	if dir := os.Getenv("XDG_CONFIG_HOME"); dir != "" {
		return filepath.Join(dir, "karabiner-profile-manager", "config.json")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "karabiner-profile-manager", "config.json")
	}
	return filepath.Join(home, ".config", "karabiner-profile-manager", "config.json")
}

// loadConfigFile reads path. A missing file is only tolerated when the user
// did not ask for that path explicitly: silently ignoring a --config the
// user typed, or a typo inside the file, would leave the daemon running with
// settings nobody intended.
func loadConfigFile(path string, explicit bool) (*fileConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) && !explicit {
			return nil, nil
		}
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	var fc fileConfig
	if err := dec.Decode(&fc); err != nil {
		return nil, fmt.Errorf("config file %s: %w", path, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, fmt.Errorf("config file %s: unexpected trailing data after the top-level JSON value", path)
	}
	return &fc, nil
}

// ------------------------------------------------------------- flag setup

func registerConfigFlag(fs *flag.FlagSet, p *string) {
	fs.StringVar(p, "config", defaultConfigFile(), "Path to the config file. Values in it are used for any flag not given on the command line.")
}

func registerSwitchFlags(fs *flag.FlagSet, o *options, withLockFile bool) {
	fs.StringVar(&o.externalProfile, "external-profile", "", "Profile when a matched external keyboard is present (REQUIRED)")
	fs.StringVar(&o.builtinProfile, "builtin-profile", "", "Profile when it is absent (REQUIRED)")
	fs.Var(&o.devices, "device", "Target device as \"vendor:product\" in DECIMAL. Repeatable. REQUIRED (at least one).")
	fs.StringVar(&o.karabinerCLI, "karabiner-cli", "", "Path to karabiner_cli (default: auto-detect the Karabiner-Elements install)")
	fs.DurationVar(&o.debounce, "debounce", time.Second, "Device state must hold this long before acting")
	fs.DurationVar(&o.settle, "settle", 3*time.Second, "Ignore device events for this long after switching")
	fs.BoolVar(&o.switchOnStartup, "switch-on-startup", true, "Match current state once at startup")
	fs.IntVar(&o.guardMax, "guard-max", 5, "Pause if more than this many switches occur in --guard-window")
	fs.DurationVar(&o.guardWindow, "guard-window", time.Minute, "Guard observation window")
	fs.DurationVar(&o.guardPause, "guard-pause", 5*time.Minute, "How long to pause when the guard trips")
	if withLockFile {
		fs.StringVar(&o.lockFile, "lock-file", defaultLockFile(), "Lock file guaranteeing only one watch runs at a time")
	}
}

func registerPathFlags(fs *flag.FlagSet, o *configOptions) {
	dir := defaultConfigDir()
	fs.StringVar(&o.commonPath, "common", filepath.Join(dir, "profile-common.json"), "Path to profile-common.json")
	fs.StringVar(&o.profilesPath, "profiles", filepath.Join(dir, "profiles.json"), "Path to profiles.json")
	fs.StringVar(&o.karabinerPath, "karabiner", defaultKarabinerPath(), "Path to karabiner.json")
}

// flagsSet reports which flags were actually present on the command line.
func flagsSet(fs *flag.FlagSet) map[string]bool {
	seen := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) { seen[f.Name] = true })
	return seen
}

// ---------------------------------------------------------------- merging

// sourceOf records, per flag name, whether the effective value came from the
// command line, the config file or the built-in default.
type sourceOf map[string]string

const (
	srcFlag    = "flag"
	srcConfig  = "config"
	srcDefault = "default"
)

func (s sourceOf) get(name string) string {
	if v, ok := s[name]; ok {
		return v
	}
	return srcDefault
}

// merger applies one config key at a time, honouring precedence.
type merger struct {
	seen map[string]bool
	src  sourceOf
	err  error
}

func newMerger(seen map[string]bool, src sourceOf) *merger {
	return &merger{seen: seen, src: src}
}

// claim reports whether the config file may still supply this flag.
func (m *merger) claim(flagName string) bool {
	if m.seen[flagName] {
		m.src[flagName] = srcFlag
		return false
	}
	m.src[flagName] = srcDefault
	return true
}

func (m *merger) str(flagName, key string, dst *string, v *string) {
	if !m.claim(flagName) || v == nil {
		return
	}
	*dst = *v
	m.src[flagName] = srcConfig
}

func (m *merger) boolean(flagName, key string, dst *bool, v *bool) {
	if !m.claim(flagName) || v == nil {
		return
	}
	*dst = *v
	m.src[flagName] = srcConfig
}

func (m *merger) duration(flagName, key string, dst *time.Duration, v *string) {
	if !m.claim(flagName) || v == nil {
		return
	}
	d, err := time.ParseDuration(*v)
	if err != nil {
		m.fail(fmt.Errorf("key %q: invalid duration %q", key, *v))
		return
	}
	*dst = d
	m.src[flagName] = srcConfig
}

func (m *merger) integer(flagName, key string, dst *int, v *json.Number) {
	if !m.claim(flagName) || v == nil {
		return
	}
	n, err := v.Int64()
	if err != nil {
		m.fail(fmt.Errorf("key %q: %q is not an integer", key, v.String()))
		return
	}
	*dst = int(n)
	m.src[flagName] = srcConfig
}

func (m *merger) deviceList(flagName, key string, dst *deviceFlags, v *[]string) {
	if !m.claim(flagName) || v == nil {
		return
	}
	var list deviceFlags
	for _, spec := range *v {
		id, err := ParseDeviceSpec(spec)
		if err != nil {
			m.fail(fmt.Errorf("key %q: %v", key, err))
			return
		}
		list = append(list, id)
	}
	*dst = list
	m.src[flagName] = srcConfig
}

func (m *merger) fail(err error) {
	if m.err == nil {
		m.err = err
	}
}

// mergeSwitchConfig folds the config file into the watch/once options.
func mergeSwitchConfig(o *options, fc *fileConfig, seen map[string]bool, src sourceOf, path string) error {
	m := newMerger(seen, src)
	m.str("external-profile", "externalProfile", &o.externalProfile, pick(fc, func(c *fileConfig) *string { return c.ExternalProfile }))
	m.str("builtin-profile", "builtinProfile", &o.builtinProfile, pick(fc, func(c *fileConfig) *string { return c.BuiltinProfile }))
	m.deviceList("device", "devices", &o.devices, pick(fc, func(c *fileConfig) *[]string { return c.Devices }))
	m.str("karabiner-cli", "karabinerCli", &o.karabinerCLI, pick(fc, func(c *fileConfig) *string { return c.KarabinerCLI }))
	m.duration("debounce", "debounce", &o.debounce, pick(fc, func(c *fileConfig) *string { return c.Debounce }))
	m.duration("settle", "settle", &o.settle, pick(fc, func(c *fileConfig) *string { return c.Settle }))
	m.boolean("switch-on-startup", "switchOnStartup", &o.switchOnStartup, pick(fc, func(c *fileConfig) *bool { return c.SwitchOnStartup }))
	m.integer("guard-max", "guardMax", &o.guardMax, pick(fc, func(c *fileConfig) *json.Number { return c.GuardMax }))
	m.duration("guard-window", "guardWindow", &o.guardWindow, pick(fc, func(c *fileConfig) *string { return c.GuardWindow }))
	m.duration("guard-pause", "guardPause", &o.guardPause, pick(fc, func(c *fileConfig) *string { return c.GuardPause }))
	m.str("lock-file", "lockFile", &o.lockFile, pick(fc, func(c *fileConfig) *string { return c.LockFile }))
	return wrapConfigErr(path, m.err)
}

// mergePathConfig folds the config file into the init/apply/capture paths.
func mergePathConfig(co *configOptions, fc *fileConfig, seen map[string]bool, src sourceOf, path string) error {
	m := newMerger(seen, src)
	m.str("common", "common", &co.commonPath, pick(fc, func(c *fileConfig) *string { return c.Common }))
	m.str("profiles", "profiles", &co.profilesPath, pick(fc, func(c *fileConfig) *string { return c.Profiles }))
	m.str("karabiner", "karabiner", &co.karabinerPath, pick(fc, func(c *fileConfig) *string { return c.Karabiner }))
	return wrapConfigErr(path, m.err)
}

// pick reads a field out of a config that may not exist at all.
func pick[T any](fc *fileConfig, f func(*fileConfig) *T) *T {
	if fc == nil {
		return nil
	}
	return f(fc)
}

func wrapConfigErr(path string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("config file %s: %w", path, err)
}

// ------------------------------------------------------- config subcommand

// runShowConfig prints the effective configuration and where each value came
// from - the first thing anyone needs when `brew services` misbehaves.
func runShowConfig(args []string, out, errOut io.Writer) int {
	var o options
	co := &configOptions{}
	var cfgPath string

	fs := newFlagSet("config", errOut)
	registerConfigFlag(fs, &cfgPath)
	registerSwitchFlags(fs, &o, true)
	registerPathFlags(fs, co)
	if err := fs.Parse(args); err != nil {
		return exitUsage
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(errOut, "config takes no arguments\n")
		return exitUsage
	}

	seen := flagsSet(fs)
	fc, err := loadConfigFile(cfgPath, seen["config"])
	if err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	src := sourceOf{}
	if err := mergeSwitchConfig(&o, fc, seen, src, cfgPath); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}
	if err := mergePathConfig(co, fc, seen, src, cfgPath); err != nil {
		fmt.Fprintf(errOut, "error: %v\n", err)
		return exitError
	}

	if fc == nil {
		fmt.Fprintf(out, "config file: none found (looked for %s)\n", cfgPath)
	} else {
		fmt.Fprintf(out, "config file: %s\n", cfgPath)
	}
	fmt.Fprintln(out)

	devices := strings.Join(o.devices, " ")
	if devices == "" {
		devices = "(none)"
	}
	rows := []struct{ key, flagName, value string }{
		{"externalProfile", "external-profile", quoteOrNone(o.externalProfile)},
		{"builtinProfile", "builtin-profile", quoteOrNone(o.builtinProfile)},
		{"devices", "device", devices},
		{"karabinerCli", "karabiner-cli", describeCLI(o.karabinerCLI)},
		{"debounce", "debounce", o.debounce.String()},
		{"settle", "settle", o.settle.String()},
		{"switchOnStartup", "switch-on-startup", fmt.Sprintf("%t", o.switchOnStartup)},
		{"guardMax", "guard-max", fmt.Sprintf("%d", o.guardMax)},
		{"guardWindow", "guard-window", o.guardWindow.String()},
		{"guardPause", "guard-pause", o.guardPause.String()},
		{"lockFile", "lock-file", o.lockFile},
		{"common", "common", co.commonPath},
		{"profiles", "profiles", co.profilesPath},
		{"karabiner", "karabiner", co.karabinerPath},
	}
	width := 0
	for _, r := range rows {
		if len(r.value) > width {
			width = len(r.value)
		}
	}
	for _, r := range rows {
		fmt.Fprintf(out, "%-16s %-*s  %s\n", r.key, width, r.value, src.get(r.flagName))
	}
	return exitOK
}

// describeCLI shows what an empty --karabiner-cli resolves to right now.
func describeCLI(path string) string {
	if path != "" {
		return path
	}
	if p, err := newSwitcher("").resolve(); err == nil {
		return "auto: " + p
	}
	return "auto: (not found)"
}

func quoteOrNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}
