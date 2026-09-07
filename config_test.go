package main

import (
	"bytes"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A karabiner.json whose two profiles share an identical common body and
// differ only in virtual_hid_keyboard - the mixed-layout setup this tool
// exists for. "future_key" stands in for a Karabiner key this tool has never
// heard of; it must survive verbatim.
const sampleKarabiner = `{
  "global": { "check_for_updates_on_startup": true },
  "profiles": [
    {
      "name": "US",
      "selected": false,
      "parameters": { "delay_milliseconds_before_open_device": 1000 },
      "simple_modifications": [
        { "from": { "key_code": "caps_lock" }, "to": [ { "key_code": "left_control" } ] }
      ],
      "complex_modifications": {
        "parameters": { "basic.to_if_alone_timeout_milliseconds": 1000 },
        "rules": [ { "description": "rule one", "manipulators": [] } ]
      },
      "fn_function_keys": [],
      "devices": [],
      "virtual_hid_keyboard": { "country_code": 0, "keyboard_type_v2": "ansi" }
    },
    {
      "name": "JIS",
      "selected": true,
      "simple_modifications": [
        { "from": { "key_code": "caps_lock" }, "to": [ { "key_code": "left_control" } ] }
      ],
      "complex_modifications": {
        "parameters": { "basic.to_if_alone_timeout_milliseconds": 1000 },
        "rules": [ { "description": "rule one", "manipulators": [] } ]
      },
      "fn_function_keys": [],
      "devices": [],
      "virtual_hid_keyboard": {
        "country_code": 45,
        "keyboard_type_v2": "jis",
        "future_key": { "nested": [ 1, 2 ] }
      }
    }
  ]
}`

type env struct {
	t         *testing.T
	dir       string
	common    string
	profiles  string
	karabiner string
	out       bytes.Buffer
	errOut    bytes.Buffer
}

func newEnv(t *testing.T, karabinerJSON string) *env {
	t.Helper()
	dir := t.TempDir()
	e := &env{
		t:         t,
		dir:       dir,
		common:    filepath.Join(dir, "profile-common.json"),
		profiles:  filepath.Join(dir, "profiles.json"),
		karabiner: filepath.Join(dir, "karabiner.json"),
	}
	if karabinerJSON != "" {
		e.write(e.karabiner, karabinerJSON)
	}
	return e
}

func (e *env) write(path, content string) {
	e.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatalf("write %s: %v", path, err)
	}
}

func (e *env) read(path string) string {
	e.t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		e.t.Fatalf("read %s: %v", path, err)
	}
	return string(b)
}

func (e *env) decode(path string) any {
	e.t.Helper()
	var v any
	if err := readJSONFile(path, &v); err != nil {
		e.t.Fatalf("decode %s: %v", path, err)
	}
	return v
}

// run invokes the real CLI entry point so subcommand dispatch is covered too.
func (e *env) run(cmd string, extra ...string) int {
	e.t.Helper()
	e.out.Reset()
	e.errOut.Reset()
	args := append([]string{cmd,
		"--common", e.common,
		"--profiles", e.profiles,
		"--karabiner", e.karabiner,
	}, extra...)
	return run(args, &e.out, &e.errOut)
}

func (e *env) output() string { return e.out.String() + e.errOut.String() }

func (e *env) mustRun(cmd string, extra ...string) {
	e.t.Helper()
	if code := e.run(cmd, extra...); code != exitOK {
		e.t.Fatalf("%s exited %d\n%s", cmd, code, e.output())
	}
}

// editProfiles rewrites profiles.json through a decode/encode cycle after
// applying fn to the decoded array.
func (e *env) editProfiles(fn func(profiles []object)) {
	e.t.Helper()
	p, err := readProfiles(e.profiles)
	if err != nil {
		e.t.Fatalf("read profiles: %v", err)
	}
	fn(p)
	if err := writeJSONFileAtomic(e.profiles, []object(p)); err != nil {
		e.t.Fatalf("write profiles: %v", err)
	}
}

// editCommon adds a second complex_modifications rule, i.e. the ordinary
// "the user edited the shared source" change.
func (e *env) editCommon() {
	e.t.Helper()
	c, err := readCommon(e.common)
	if err != nil {
		e.t.Fatalf("read common: %v", err)
	}
	cm := c["complex_modifications"].(object)
	cm["rules"] = append(cm["rules"].([]any), object{"description": "rule two", "manipulators": []any{}})
	if err := writeJSONFileAtomic(e.common, c); err != nil {
		e.t.Fatalf("write common: %v", err)
	}
}

func selectedNameIn(t *testing.T, path string) string {
	t.Helper()
	cfg, err := readKarabiner(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var selected []string
	for _, p := range cfg.profiles {
		if b, ok := p["selected"].(bool); ok && b {
			selected = append(selected, profileName(p))
		}
	}
	if len(selected) != 1 {
		t.Fatalf("want exactly one selected profile, got %v", selected)
	}
	return selected[0]
}

// ------------------------------------------------------------------ init

func TestInitWritesBothSourceFiles(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")

	common, err := readCommon(e.common)
	if err != nil {
		t.Fatalf("read common: %v", err)
	}
	for _, k := range commonFields {
		if _, ok := common[k]; !ok {
			t.Errorf("profile-common.json is missing %q", k)
		}
	}
	if _, ok := common["name"]; ok {
		t.Error("profile-common.json must not contain per-profile keys")
	}
	if _, ok := common["virtual_hid_keyboard"]; ok {
		t.Error("profile-common.json must not contain virtual_hid_keyboard")
	}
	profs, err := readProfiles(e.profiles)
	if err != nil {
		t.Fatalf("read profiles: %v", err)
	}
	if got := profs.names(); len(got) != 2 || got[0] != "US" || got[1] != "JIS" {
		t.Errorf("profiles.json order = %v, want [US JIS]", got)
	}
	for _, p := range profs {
		if _, ok := p["selected"]; ok {
			t.Error("profiles.json must not carry the machine-local `selected` key")
		}
		for _, k := range commonFields {
			if _, ok := p[k]; ok {
				t.Errorf("profiles.json entry carries common field %q", k)
			}
		}
	}
}

func TestInitOmitsVirtualHidKeyboardWhenAbsent(t *testing.T) {
	e := newEnv(t, `{"profiles":[{"name":"A","selected":true,"simple_modifications":[]}]}`)
	e.mustRun("init")
	if strings.Contains(e.read(e.profiles), "virtual_hid_keyboard") {
		t.Errorf("profiles.json should omit an absent virtual_hid_keyboard:\n%s", e.read(e.profiles))
	}
}

func TestInitRefusesToOverwriteWithoutForce(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.write(e.common, "{}")
	if code := e.run("init"); code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, e.output())
	}
	if got := e.read(e.common); got != "{}" {
		t.Errorf("existing file was overwritten: %q", got)
	}
	if !strings.Contains(e.output(), "profile-common.json already exists") {
		t.Errorf("message does not name the existing file:\n%s", e.output())
	}
	e.mustRun("init", "--force")
	if got := e.read(e.common); got == "{}" {
		t.Error("--force did not overwrite")
	}
}

func TestInitFailsWhenProfilesDifferAndSucceedsWithFromProfile(t *testing.T) {
	divergent := `{
  "profiles": [
    { "name": "US",  "selected": true,  "simple_modifications": [], "devices": [] },
    { "name": "JIS", "selected": false, "simple_modifications": [ { "from": { "key_code": "a" }, "to": [ { "key_code": "b" } ] } ], "devices": [] }
  ]
}`
	e := newEnv(t, divergent)
	if code := e.run("init"); code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, e.output())
	}
	out := e.output()
	for _, want := range []string{`"JIS"`, "simple_modifications", "--from-profile"} {
		if !strings.Contains(out, want) {
			t.Errorf("diagnostic does not mention %q:\n%s", want, out)
		}
	}
	if fileExists(e.common) || fileExists(e.profiles) {
		t.Fatal("a failed init must not write anything")
	}

	e.mustRun("init", "--from-profile", "JIS")
	common, err := readCommon(e.common)
	if err != nil {
		t.Fatalf("read common: %v", err)
	}
	if len(arrayAt(common, "simple_modifications")) != 1 {
		t.Errorf("--from-profile JIS did not take JIS's body: %v", common)
	}
}

func TestInitDryRunWritesNothing(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init", "--dry-run")
	if fileExists(e.common) || fileExists(e.profiles) {
		t.Fatal("--dry-run wrote a file")
	}
	if !strings.Contains(e.output(), "would write") {
		t.Errorf("--dry-run printed nothing useful:\n%s", e.output())
	}
}

// --------------------------------------------------- number fidelity

func TestCountryCodeSurvivesInitApplyRoundTripAsInteger(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	if got := e.read(e.profiles); !strings.Contains(got, `"country_code": 45`) {
		t.Fatalf("init mangled country_code:\n%s", got)
	}
	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	got := e.read(e.karabiner)
	if !strings.Contains(got, `"country_code": 45`) {
		t.Fatalf("apply mangled country_code:\n%s", got)
	}
	for _, bad := range []string{"45.0", "4.5e+01", `"45"`} {
		if strings.Contains(got, bad) {
			t.Errorf("country_code round-tripped as %s:\n%s", bad, got)
		}
	}
}

func TestUnknownVirtualHidKeyboardKeyIsPreservedVerbatim(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	profs, err := readProfiles(e.profiles)
	if err != nil {
		t.Fatal(err)
	}
	vhk, ok := profs[1]["virtual_hid_keyboard"].(object)
	if !ok {
		t.Fatalf("profiles.json lost virtual_hid_keyboard: %v", profs[1])
	}
	future, ok := vhk["future_key"].(object)
	if !ok {
		t.Fatalf("unknown key was dropped: %v", vhk)
	}
	if len(future["nested"].([]any)) != 2 {
		t.Errorf("unknown key's value was rewritten: %v", future)
	}

	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	if !strings.Contains(e.read(e.karabiner), `"future_key"`) {
		t.Errorf("apply dropped the unknown key:\n%s", e.read(e.karabiner))
	}
}

// ----------------------------------------------------------------- apply

func TestApplyPreservesSelectedProfileByName(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	if got := selectedNameIn(t, e.karabiner); got != "JIS" {
		t.Fatalf("fixture selected = %q", got)
	}
	e.editCommon()
	e.mustRun("apply", "--force")
	if got := selectedNameIn(t, e.karabiner); got != "JIS" {
		t.Errorf("selected = %q, want JIS preserved by name", got)
	}
}

func TestApplySelectsFirstProfileWhenSelectedNameIsGone(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	e.editProfiles(func(profiles []object) { profiles[1]["name"] = "JIS-renamed" })
	e.mustRun("apply", "--force")
	if got := selectedNameIn(t, e.karabiner); got != "US" {
		t.Errorf("selected = %q, want the first profile US", got)
	}
}

func TestApplySelectsFirstProfileWhenKarabinerJSONIsAbsent(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	if got := selectedNameIn(t, e.karabiner); got != "US" {
		t.Errorf("selected = %q, want the first profile US", got)
	}
}

func TestApplyIsIdempotentAndWritesNothingTheSecondTime(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	first := e.read(e.karabiner)
	fi, err := os.Stat(e.karabiner)
	if err != nil {
		t.Fatal(err)
	}

	e.mustRun("apply")
	if !strings.Contains(e.output(), "already up to date") {
		t.Errorf("second apply did not report idempotency:\n%s", e.output())
	}
	fi2, err := os.Stat(e.karabiner)
	if err != nil {
		t.Fatal(err)
	}
	if !fi2.ModTime().Equal(fi.ModTime()) {
		t.Error("second apply rewrote the file")
	}
	if e.read(e.karabiner) != first {
		t.Error("second apply changed the file contents")
	}
}

func TestApplyRefusesOnDriftAndProceedsWithForce(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")

	// Simulate an edit made in Karabiner's GUI to the selected profile.
	drifted := strings.Replace(sampleKarabiner, `"rule one"`, `"edited in the GUI"`, -1)
	e.write(e.karabiner, drifted)

	if code := e.run("apply"); code != exitDrifted {
		t.Fatalf("exit = %d, want %d\n%s", code, exitDrifted, e.output())
	}
	if e.read(e.karabiner) != drifted {
		t.Error("a refused apply must change nothing")
	}
	out := e.output()
	for _, want := range []string{
		"complex_modifications",
		"local changes detected in karabiner.json.",
		"run `capture` to keep them, or `apply --force` to discard them.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("drift report does not mention %q:\n%s", want, out)
		}
	}

	if code := e.run("apply", "--force"); code != exitOK {
		t.Fatalf("--force exit = %d\n%s", code, e.output())
	}
	if strings.Contains(e.read(e.karabiner), "edited in the GUI") {
		t.Error("--force did not discard the local change")
	}
}

func TestApplyDryRunWritesNothingOnDrift(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	e.editCommon()
	before := e.read(e.karabiner)
	if code := e.run("apply", "--dry-run", "--force"); code != exitOK {
		t.Fatalf("exit = %d\n%s", code, e.output())
	}
	if e.read(e.karabiner) != before {
		t.Error("--dry-run wrote karabiner.json")
	}
	if !strings.Contains(e.output(), "would write") {
		t.Errorf("--dry-run printed nothing useful:\n%s", e.output())
	}
}

func TestApplyRejectsInvalidProfilesWithUsageExit(t *testing.T) {
	cases := map[string]string{
		"empty":        `[]`,
		"missing name": `[{"virtual_hid_keyboard":{}}]`,
		"empty name":   `[{"name":""}]`,
		"duplicate":    `[{"name":"A"},{"name":"A"}]`,
	}
	for label, content := range cases {
		t.Run(label, func(t *testing.T) {
			e := newEnv(t, sampleKarabiner)
			e.write(e.common, "{}")
			e.write(e.profiles, content)
			if code := e.run("apply"); code != exitUsage {
				t.Fatalf("exit = %d, want %d\n%s", code, exitUsage, e.output())
			}
		})
	}
}

func TestApplyPreservesUnmanagedKeys(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	e.editCommon()
	e.mustRun("apply", "--force")
	got := e.read(e.karabiner)
	if !strings.Contains(got, "check_for_updates_on_startup") {
		t.Errorf("apply dropped the top-level global block:\n%s", got)
	}
	if !strings.Contains(got, "delay_milliseconds_before_open_device") {
		t.Errorf("apply dropped a per-profile key it does not manage:\n%s", got)
	}
}

func TestApplyOutputIsByteStableAcrossRuns(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	commonBytes := e.read(e.common)
	profileBytes := e.read(e.profiles)

	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	first := e.read(e.karabiner)
	if err := os.Remove(e.karabiner); err != nil {
		t.Fatal(err)
	}
	e.mustRun("apply")
	if second := e.read(e.karabiner); second != first {
		t.Errorf("apply is not byte-stable:\n%s\n---\n%s", first, second)
	}

	e.mustRun("init", "--force")
	if e.read(e.common) != commonBytes || e.read(e.profiles) != profileBytes {
		t.Error("init is not byte-stable on identical input")
	}
	if !strings.HasSuffix(first, "\n") {
		t.Error("output should end with a newline")
	}
	if !strings.Contains(first, "\n  \"profiles\": [") {
		t.Errorf("output is not 2-space indented:\n%s", first)
	}
}

// --------------------------------------------------------------- capture

func TestCaptureTakesTheSelectedProfileBody(t *testing.T) {
	// "US" comes first but "JIS" is selected, and only "JIS" has the rule.
	mixed := `{
  "profiles": [
    { "name": "US",  "selected": false, "simple_modifications": [], "complex_modifications": { "rules": [] }, "virtual_hid_keyboard": { "country_code": 0 } },
    { "name": "JIS", "selected": true,  "simple_modifications": [], "complex_modifications": { "rules": [ { "description": "only in the selected profile" } ] }, "virtual_hid_keyboard": { "country_code": 45 } }
  ]
}`
	e := newEnv(t, mixed)
	e.mustRun("capture")
	common, err := readCommon(e.common)
	if err != nil {
		t.Fatal(err)
	}
	if len(rulesOf(common)) != 1 {
		t.Fatalf("capture took the first profile's body, not the selected one: %v", common)
	}
	if !strings.Contains(e.output(), `"US"`) {
		t.Errorf("capture did not warn about the diverging profile:\n%s", e.output())
	}
	profs, err := readProfiles(e.profiles)
	if err != nil {
		t.Fatal(err)
	}
	if got := profs.names(); len(got) != 2 || got[0] != "US" {
		t.Errorf("profiles.json = %v, want both profiles in file order", got)
	}
}

func TestCaptureAdoptsAProfileCreatedInTheGUI(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")

	withNew := strings.Replace(sampleKarabiner, `  "profiles": [`,
		`  "profiles": [
    { "name": "New", "selected": false, "simple_modifications": [ { "from": { "key_code": "caps_lock" }, "to": [ { "key_code": "left_control" } ] } ], "complex_modifications": { "parameters": { "basic.to_if_alone_timeout_milliseconds": 1000 }, "rules": [ { "description": "rule one", "manipulators": [] } ] }, "fn_function_keys": [], "devices": [], "virtual_hid_keyboard": { "country_code": 7, "keyboard_type_v2": "iso" } },`, 1)
	e.write(e.karabiner, withNew)

	e.mustRun("capture")
	if !strings.Contains(e.output(), `profiles added: "New"`) {
		t.Errorf("capture did not report the added profile:\n%s", e.output())
	}
	profs, err := readProfiles(e.profiles)
	if err != nil {
		t.Fatal(err)
	}
	if len(profs) != 3 {
		t.Fatalf("profiles.json has %d entries, want 3", len(profs))
	}
	if !strings.Contains(e.read(e.profiles), `"country_code": 7`) {
		t.Errorf("the new profile's virtual_hid_keyboard was not carried through:\n%s", e.read(e.profiles))
	}
}

func TestCaptureReportsNoChangesAndSummarisesChanges(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	e.mustRun("capture")
	if !strings.Contains(e.output(), "no changes") {
		t.Errorf("capture of an unchanged config should say so:\n%s", e.output())
	}

	edited := strings.Replace(sampleKarabiner,
		`"rules": [ { "description": "rule one", "manipulators": [] } ]`,
		`"rules": [ { "description": "rule one", "manipulators": [] }, { "description": "rule two", "manipulators": [] } ]`, -1)
	e.write(e.karabiner, edited)
	e.mustRun("capture")
	if !strings.Contains(e.output(), "complex_modifications: 1 rule(s) added") {
		t.Errorf("capture summary is missing the rule count:\n%s", e.output())
	}
}

func TestCaptureDryRunWritesNothing(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("capture", "--dry-run")
	if fileExists(e.common) || fileExists(e.profiles) {
		t.Fatal("--dry-run wrote a source file")
	}
}

func TestCaptureThenApplyIsClean(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	drifted := strings.Replace(sampleKarabiner, `"rule one"`, `"edited in the GUI"`, -1)
	e.write(e.karabiner, drifted)

	if code := e.run("apply"); code != exitDrifted {
		t.Fatalf("expected drift, exit = %d", code)
	}
	e.mustRun("capture")
	if code := e.run("apply"); code != exitOK {
		t.Fatalf("apply after capture exit = %d\n%s", code, e.output())
	}
	if !strings.Contains(e.output(), "already up to date") {
		t.Errorf("apply after capture should be a no-op:\n%s", e.output())
	}
}

// -------------------------------------------------------------- dispatch

func TestSubcommandDispatch(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := run(nil, &out, &errOut); code != exitUsage {
		t.Errorf("no subcommand: exit = %d, want %d", code, exitUsage)
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"frobnicate"}, &out, &errOut); code != exitUsage {
		t.Errorf("unknown subcommand: exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "unknown subcommand") {
		t.Errorf("no diagnostic for an unknown subcommand: %q", errOut.String())
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"version"}, &out, &errOut); code != exitOK {
		t.Errorf("version: exit = %d", code)
	}
	// `version` reports the version, the commit, how the binary was built and
	// the Go toolchain - a bug report needs all four. Assert each field is
	// present rather than pinning the exact layout.
	for _, want := range []string{version, commit, channel, runtime.Version()} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("version output %q does not mention %q", out.String(), want)
		}
	}
	out.Reset()
	errOut.Reset()
	if code := run([]string{"once"}, &out, &errOut); code != exitUsage {
		t.Errorf("once without required flags: exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), "--external-profile") {
		t.Errorf("missing-flag diagnostic is not precise: %q", errOut.String())
	}
}

// ------------------------------------------------------------ json rules

func TestEncodeJSONDoesNotEscapeHTML(t *testing.T) {
	b, err := encodeJSON(object{"description": `a < b && c > d`})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `a < b && c > d`) {
		t.Errorf("HTML escaping is on: %s", b)
	}
}

func TestDecodeJSONKeepsNumbersExact(t *testing.T) {
	var v any
	if err := decodeJSON([]byte(`{"country_code":45,"big":12345678901234567890}`), &v); err != nil {
		t.Fatal(err)
	}
	b, err := encodeJSON(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"country_code": 45`, `"big": 12345678901234567890`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("missing %s in:\n%s", want, b)
		}
	}
}

func TestDecodeJSONRejectsTrailingGarbage(t *testing.T) {
	var v any
	if err := decodeJSON([]byte(`{"a":1} {"b":2}`), &v); err == nil {
		t.Error("trailing data was accepted")
	}
}

func TestWriteFileAtomicLeavesNoTempFiles(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "out.json")
	if err := writeJSONFileAtomic(path, object{"a": "b"}); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "out.json" {
		t.Errorf("stray files left behind: %v", entries)
	}
}

// Karabiner omits "selected" entirely rather than writing false. If compose
// spells it out, a file Karabiner has rewritten compares unequal to what apply
// produces, so apply writes on every run and Karabiner reloads every time.
func TestApplyOmitsSelectedWhenFalse(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	e.mustRun("init")
	// Remove the existing file so apply composes one from scratch; otherwise it
	// (correctly) leaves the current file alone as semantically equivalent.
	if err := os.Remove(e.karabiner); err != nil {
		t.Fatalf("remove karabiner.json: %v", err)
	}
	e.mustRun("apply")

	root, ok := e.decode(e.karabiner).(object)
	if !ok {
		t.Fatalf("karabiner.json is not a JSON object")
	}
	profiles, ok := root["profiles"].([]any)
	if !ok {
		t.Fatalf(`"profiles" is not an array`)
	}

	selectedCount := 0
	for _, raw := range profiles {
		profile, ok := raw.(object)
		if !ok {
			t.Fatalf("profile entry is not a JSON object")
		}
		name, _ := profile["name"].(string)
		value, present := profile["selected"]
		switch {
		case !present:
			// Correct: the field is omitted for a non-selected profile.
		case value == true:
			selectedCount++
		default:
			t.Errorf("profile %q: %q must be omitted when false, got %v", name, "selected", value)
		}
	}
	if selectedCount != 1 {
		t.Errorf("want exactly one selected profile, got %d", selectedCount)
	}
}

// The two spellings mean the same thing to Karabiner, so a config that spells
// out "selected": false must be recognised as current. Rewriting it purely to
// change the spelling would make Karabiner reload for no reason.
func TestApplyTreatsExplicitSelectedFalseAsCurrent(t *testing.T) {
	e := newEnv(t, sampleKarabiner)
	if !strings.Contains(e.read(e.karabiner), `"selected": false`) {
		t.Fatalf("fixture no longer spells out selected:false; this test would be vacuous")
	}
	e.mustRun("init")

	before := e.read(e.karabiner)
	e.mustRun("apply")

	if got := e.read(e.karabiner); got != before {
		t.Errorf("apply rewrote karabiner.json to change only the selected spelling")
	}
	if !strings.Contains(e.output(), "already up to date") {
		t.Errorf("apply did not report it was up to date; output:\n%s", e.output())
	}
}
