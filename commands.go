package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

// Exit codes shared by every subcommand.
const (
	exitOK      = 0
	exitError   = 1
	exitUsage   = 2
	exitDrifted = 3
	exitLocked  = 4
)

// configOptions are the flags shared by init/apply/capture.
type configOptions struct {
	commonPath    string
	profilesPath  string
	karabinerPath string
	fromProfile   string
	dryRun        bool
	force         bool

	out    io.Writer
	errOut io.Writer
}

func defaultConfigDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "karabiner-profile-manager")
	}
	return filepath.Join(home, ".config", "karabiner-profile-manager")
}

func defaultKarabinerPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return filepath.Join(".config", "karabiner", "karabiner.json")
	}
	return filepath.Join(home, ".config", "karabiner", "karabiner.json")
}

func (o *configOptions) printf(format string, args ...any) {
	fmt.Fprintf(o.out, format+"\n", args...)
}

func (o *configOptions) errf(format string, args ...any) {
	fmt.Fprintf(o.errOut, format+"\n", args...)
}

func quoteList(names []string) string {
	q := make([]string, 0, len(names))
	for _, n := range names {
		q = append(q, fmt.Sprintf("%q", n))
	}
	return strings.Join(q, ", ")
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// ------------------------------------------------------------------ init

func runInit(o *configOptions) int {
	cfg, err := readKarabiner(o.karabinerPath)
	if err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	if len(cfg.profiles) == 0 {
		o.errf("error: %s contains no profiles", o.karabinerPath)
		return exitError
	}

	var common object
	if o.fromProfile != "" {
		found := false
		for _, p := range cfg.profiles {
			if profileName(p) == o.fromProfile {
				common = commonOf(p)
				found = true
				break
			}
		}
		if !found {
			o.errf("error: no profile named %q in %s (have: %s)",
				o.fromProfile, o.karabinerPath, quoteList(cfg.names()))
			return exitError
		}
	} else {
		base := commonOf(cfg.profiles[0])
		baseName := profileName(cfg.profiles[0])
		var conflicts []string
		for _, p := range cfg.profiles[1:] {
			if fields := differingCommonFields(base, commonOf(p)); len(fields) > 0 {
				conflicts = append(conflicts, fmt.Sprintf("  %q differs from %q in: %s",
					profileName(p), baseName, strings.Join(fields, ", ")))
			}
		}
		if len(conflicts) > 0 {
			o.errf("error: the profiles in %s do not share a common body:", o.karabinerPath)
			for _, c := range conflicts {
				o.errf("%s", c)
			}
			o.errf("re-run with --from-profile <name> to choose the authoritative one (have: %s)",
				quoteList(cfg.names()))
			return exitError
		}
		common = base
	}

	var present []string
	for _, p := range []string{o.commonPath, o.profilesPath} {
		if fileExists(p) {
			present = append(present, p)
		}
	}
	if len(present) > 0 && !o.force {
		for _, p := range present {
			o.errf("error: %s already exists", p)
		}
		o.errf("re-run with --force to overwrite")
		return exitError
	}

	variants := make([]any, 0, len(cfg.profiles))
	for _, p := range cfg.profiles {
		variants = append(variants, variantOf(p))
	}

	if o.dryRun {
		o.printf("would write %s (%s)", o.commonPath, describeCommon(common))
		o.printf("would write %s (%d profile(s): %s)", o.profilesPath, len(cfg.profiles), quoteList(cfg.names()))
		return exitOK
	}
	if err := writeJSONFileAtomic(o.commonPath, common); err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	if err := writeJSONFileAtomic(o.profilesPath, variants); err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	o.printf("wrote %s (%s)", o.commonPath, describeCommon(common))
	o.printf("wrote %s (%d profile(s): %s)", o.profilesPath, len(cfg.profiles), quoteList(cfg.names()))
	return exitOK
}

func describeCommon(common object) string {
	parts := []string{
		fmt.Sprintf("%d complex_modifications rule(s)", len(rulesOf(common))),
		fmt.Sprintf("%d simple_modifications", len(arrayAt(common, "simple_modifications"))),
		fmt.Sprintf("%d device(s)", len(arrayAt(common, "devices"))),
	}
	return strings.Join(parts, ", ")
}

// ----------------------------------------------------------------- apply

func runApply(o *configOptions) int {
	common, err := readCommon(o.commonPath)
	if err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	profs, err := readProfiles(o.profilesPath)
	if err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	if err := profs.validate(o.profilesPath); err != nil {
		o.errf("error: %v", err)
		return exitUsage
	}

	var existing *karabinerConfig
	if fileExists(o.karabinerPath) {
		existing, err = readKarabiner(o.karabinerPath)
		if err != nil {
			o.errf("error: %v", err)
			return exitError
		}
	}

	if existing != nil && !o.force {
		if drift := detectDrift(existing, common, profs); len(drift) > 0 {
			for _, line := range drift {
				o.errf("%s", line)
			}
			o.errf("local changes detected in karabiner.json.")
			o.errf("run `capture` to keep them, or `apply --force` to discard them.")
			return exitDrifted
		}
	}

	names := profs.names()
	selected := selectionFor(existing, names)
	composed := compose(common, profs.variants(), existing, selected)

	if existing != nil && jsonEqual(withoutFalseSelected(composed), withoutFalseSelected(existing.root)) {
		o.printf("already up to date")
		return exitOK
	}

	if o.dryRun {
		o.printf("would write %s", o.karabinerPath)
		o.printf("  profiles: %s", quoteList(names))
		o.printf("  selected: %q", selected)
		if existing != nil {
			for _, line := range detectDrift(existing, common, profs) {
				o.printf("  %s", line)
			}
		}
		return exitOK
	}
	if err := writeJSONFileAtomic(o.karabinerPath, composed); err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	o.printf("wrote %s (%d profile(s), selected %q)", o.karabinerPath, len(names), selected)
	return exitOK
}

// detectDrift compares karabiner.json against what the source files describe
// and returns one human-readable line per difference. An empty result means
// the generated file still matches its sources.
func detectDrift(existing *karabinerConfig, common object, profs sourceProfiles) []string {
	var out []string

	ref, ok := existing.selectedProfile()
	refLabel := "the selected profile"
	if !ok {
		if len(existing.profiles) == 0 {
			return []string{"karabiner.json contains no profiles"}
		}
		ref = existing.profiles[0]
		refLabel = "the first profile"
	}
	if fields := differingCommonFields(common, commonOf(ref)); len(fields) > 0 {
		out = append(out, fmt.Sprintf("profile-common.json differs from %s %q in: %s",
			refLabel, profileName(ref), strings.Join(fields, ", ")))
	}

	localNames := existing.names()
	srcNames := profs.names()
	added, removed := stringsDiff(srcNames, localNames)
	if len(added) > 0 {
		out = append(out, fmt.Sprintf("profiles only in karabiner.json: %s", quoteList(added)))
	}
	if len(removed) > 0 {
		out = append(out, fmt.Sprintf("profiles only in profiles.json: %s", quoteList(removed)))
	}

	srcByName := map[string]object{}
	for _, p := range profs.variants() {
		srcByName[profileName(p)] = p
	}
	for _, p := range existing.profiles {
		name := profileName(p)
		src, ok := srcByName[name]
		if !ok {
			continue
		}
		lv, lok := p["virtual_hid_keyboard"]
		sv, sok := src["virtual_hid_keyboard"]
		if lok != sok || !jsonEqual(lv, sv) {
			out = append(out, fmt.Sprintf("profile %q: virtual_hid_keyboard differs", name))
		}
	}
	return out
}

// --------------------------------------------------------------- capture

func runCapture(o *configOptions) int {
	cfg, err := readKarabiner(o.karabinerPath)
	if err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	if len(cfg.profiles) == 0 {
		o.errf("error: %s contains no profiles", o.karabinerPath)
		return exitError
	}

	// Karabiner's GUI only ever edits the profile that is selected, so that
	// profile is the source of truth for the shared body.
	ref, ok := cfg.selectedProfile()
	if !ok {
		ref = cfg.profiles[0]
		o.errf("warning: no profile is selected in %s; using the first profile %q",
			o.karabinerPath, profileName(ref))
	}
	newCommon := commonOf(ref)
	refName := profileName(ref)

	for _, p := range cfg.profiles {
		if profileName(p) == refName {
			continue
		}
		if fields := differingCommonFields(newCommon, commonOf(p)); len(fields) > 0 {
			o.errf("warning: profile %q differs from the selected profile %q in: %s (the next `apply` will normalise it)",
				profileName(p), refName, strings.Join(fields, ", "))
		}
	}

	newVariants := make([]any, 0, len(cfg.profiles))
	for _, p := range cfg.profiles {
		newVariants = append(newVariants, variantOf(p))
	}

	var oldCommon object
	if fileExists(o.commonPath) {
		oldCommon, err = readCommon(o.commonPath)
		if err != nil {
			o.errf("error: %v", err)
			return exitError
		}
	}
	var oldNames []string
	if fileExists(o.profilesPath) {
		oldProfs, err := readProfiles(o.profilesPath)
		if err != nil {
			o.errf("error: %v", err)
			return exitError
		}
		oldNames = oldProfs.names()
	}

	summary := summarizeCapture(oldCommon, newCommon, oldNames, cfg.names())
	if len(summary) == 0 {
		o.printf("no changes; source files are already up to date")
	} else {
		for _, line := range summary {
			o.printf("%s", line)
		}
	}

	if o.dryRun {
		o.printf("dry run: nothing written")
		return exitOK
	}
	if err := writeJSONFileAtomic(o.commonPath, newCommon); err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	if err := writeJSONFileAtomic(o.profilesPath, newVariants); err != nil {
		o.errf("error: %v", err)
		return exitError
	}
	o.printf("wrote %s and %s", o.commonPath, o.profilesPath)
	return exitOK
}

// summarizeCapture describes what capture changes in the source files.
func summarizeCapture(oldCommon, newCommon object, oldNames, newNames []string) []string {
	var out []string

	added, removed := stringsDiff(canonicalStrings(rulesOf(oldCommon)), canonicalStrings(rulesOf(newCommon)))
	if len(added) > 0 || len(removed) > 0 {
		out = append(out, fmt.Sprintf("complex_modifications: %d rule(s) added, %d removed", len(added), len(removed)))
	}
	for _, key := range []string{"simple_modifications", "fn_function_keys", "devices"} {
		oldItems := arrayAt(oldCommon, key)
		newItems := arrayAt(newCommon, key)
		if jsonEqual(oldItems, newItems) {
			continue
		}
		a, r := stringsDiff(canonicalStrings(oldItems), canonicalStrings(newItems))
		out = append(out, fmt.Sprintf("%s: changed (%d -> %d entries, %d added, %d removed)",
			key, len(oldItems), len(newItems), len(a), len(r)))
	}
	pAdded, pRemoved := stringsDiff(oldNames, newNames)
	if len(pAdded) > 0 {
		out = append(out, fmt.Sprintf("profiles added: %s", quoteList(pAdded)))
	}
	if len(pRemoved) > 0 {
		out = append(out, fmt.Sprintf("profiles removed: %s", quoteList(pRemoved)))
	}
	return out
}
