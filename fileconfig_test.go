package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestMain points the default config path at an empty directory for the
// whole package: without it every subcommand test would read whatever config
// file the developer happens to have in their real home directory.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "kpm-test-config-")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_CONFIG_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// writeConfig drops a config file into a fresh directory and returns its
// path.
func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// showConfig runs the `config` subcommand and returns stdout, stderr and the
// exit code.
func showConfig(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := run(append([]string{"config"}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

// configRow returns the value and the source column of one row of `config`
// output.
func configRow(t *testing.T, out, key string) (value, source string) {
	t.Helper()
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[0] == key {
			return strings.Join(fields[1:len(fields)-1], " "), fields[len(fields)-1]
		}
	}
	t.Fatalf("no row for %q in:\n%s", key, out)
	return "", ""
}

// isolateConfig points the default config path at an empty temp directory so
// a test never reads the developer's real config.
func isolateConfig(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	return filepath.Join(dir, "karabiner-profile-manager", "config.json")
}

// ------------------------------------------------------------ precedence

func TestFlagBeatsConfigAndConfigBeatsDefault(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{
	  "externalProfile": "JIS",
	  "builtinProfile": "US",
	  "devices": ["1452:591"],
	  "debounce": "7s",
	  "guardMax": 9
	}`)

	out, errOut, code := showConfig(t, "--config", path, "--builtin-profile", "ANSI")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\n%s", code, exitOK, errOut)
	}
	if v, s := configRow(t, out, "externalProfile"); v != "JIS" || s != srcConfig {
		t.Errorf("externalProfile = %q from %q, want JIS from config", v, s)
	}
	if v, s := configRow(t, out, "builtinProfile"); v != "ANSI" || s != srcFlag {
		t.Errorf("builtinProfile = %q from %q, want ANSI from flag", v, s)
	}
	if v, s := configRow(t, out, "debounce"); v != "7s" || s != srcConfig {
		t.Errorf("debounce = %q from %q, want 7s from config", v, s)
	}
	if v, s := configRow(t, out, "guardMax"); v != "9" || s != srcConfig {
		t.Errorf("guardMax = %q from %q, want 9 from config", v, s)
	}
	// Untouched by both the flags and the file.
	if v, s := configRow(t, out, "settle"); v != "3s" || s != srcDefault {
		t.Errorf("settle = %q from %q, want 3s from default", v, s)
	}
	if !strings.Contains(out, path) {
		t.Errorf("output does not name the config file it used:\n%s", out)
	}
}

// The whole point of flag.Visit: an explicitly typed false must beat a true
// in the config file, which a zero-value comparison would silently discard.
func TestExplicitFalseFlagBeatsTrueInConfig(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"switchOnStartup": true, "guardMax": 7}`)

	out, errOut, code := showConfig(t, "--config", path, "--switch-on-startup=false", "--guard-max", "0")
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\n%s", code, exitOK, errOut)
	}
	if v, s := configRow(t, out, "switchOnStartup"); v != "false" || s != srcFlag {
		t.Errorf("switchOnStartup = %q from %q, want false from flag", v, s)
	}
	if v, s := configRow(t, out, "guardMax"); v != "0" || s != srcFlag {
		t.Errorf("guardMax = %q from %q, want 0 from flag", v, s)
	}
}

func TestConfigValueIsUsedWhenTheFlagIsAbsent(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"switchOnStartup": false}`)
	out, _, code := showConfig(t, "--config", path)
	if code != exitOK {
		t.Fatalf("exit = %d", code)
	}
	if v, s := configRow(t, out, "switchOnStartup"); v != "false" || s != srcConfig {
		t.Errorf("switchOnStartup = %q from %q, want false from config", v, s)
	}
}

// ------------------------------------------------------------- file rules

func TestMissingDefaultConfigFileIsNotAnError(t *testing.T) {
	want := isolateConfig(t)
	out, errOut, code := showConfig(t)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\n%s", code, exitOK, errOut)
	}
	if !strings.Contains(out, "none found") || !strings.Contains(out, want) {
		t.Errorf("output does not report the absent default path %q:\n%s", want, out)
	}
	if v, s := configRow(t, out, "debounce"); v != "1s" || s != srcDefault {
		t.Errorf("debounce = %q from %q, want 1s from default", v, s)
	}
}

func TestDefaultConfigFileRespectsXDGConfigHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	want := filepath.Join(dir, "karabiner-profile-manager", "config.json")
	if got := defaultConfigFile(); got != want {
		t.Fatalf("defaultConfigFile() = %q, want %q", got, want)
	}

	t.Setenv("XDG_CONFIG_HOME", "")
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home directory available")
	}
	want = filepath.Join(home, ".config", "karabiner-profile-manager", "config.json")
	if got := defaultConfigFile(); got != want {
		t.Fatalf("defaultConfigFile() = %q, want %q", got, want)
	}
}

func TestExplicitConfigPathThatDoesNotExistIsAnError(t *testing.T) {
	isolateConfig(t)
	missing := filepath.Join(t.TempDir(), "nope.json")
	_, errOut, code := showConfig(t, "--config", missing)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, missing) {
		t.Errorf("stderr does not name the file: %q", errOut)
	}
}

func TestMalformedConfigFileIsAnErrorNamingTheFile(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"externalProfile": "JIS",}`)
	_, errOut, code := showConfig(t, "--config", path)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, path) {
		t.Errorf("stderr does not name the file: %q", errOut)
	}
}

// A truncated or double-written file must not be half-read.
func TestConfigFileWithTrailingGarbageIsAnError(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"externalProfile": "JIS"} {"builtinProfile": "US"}`)
	_, errOut, code := showConfig(t, "--config", path)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, path) {
		t.Errorf("stderr does not name the file: %q", errOut)
	}
}

// "device" instead of "devices" would otherwise leave the allowlist empty,
// which is exactly the misconfiguration that caused a production incident.
func TestUnknownConfigKeyIsAnErrorNamingTheKey(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"device": ["1452:591"]}`)
	_, errOut, code := showConfig(t, "--config", path)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, `"device"`) {
		t.Errorf("stderr does not name the offending key: %q", errOut)
	}
	if !strings.Contains(errOut, path) {
		t.Errorf("stderr does not name the file: %q", errOut)
	}
}

func TestDurationsInConfigAreParsed(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{
	  "debounce": "250ms",
	  "settle": "1m30s",
	  "guardWindow": "2m",
	  "guardPause": "10m"
	}`)
	out, errOut, code := showConfig(t, "--config", path)
	if code != exitOK {
		t.Fatalf("exit = %d, want %d\n%s", code, exitOK, errOut)
	}
	for key, want := range map[string]string{
		"debounce":    "250ms",
		"settle":      "1m30s",
		"guardWindow": "2m0s",
		"guardPause":  "10m0s",
	} {
		if v, s := configRow(t, out, key); v != want || s != srcConfig {
			t.Errorf("%s = %q from %q, want %q from config", key, v, s, want)
		}
	}
}

func TestInvalidDurationInConfigIsAnError(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"debounce": "one second"}`)
	_, errOut, code := showConfig(t, "--config", path)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, path) || !strings.Contains(errOut, "debounce") {
		t.Errorf("stderr does not name the file and the key: %q", errOut)
	}
}

func TestInvalidDeviceSpecInConfigIsAnError(t *testing.T) {
	isolateConfig(t)
	path := writeConfig(t, `{"devices": ["not-a-device"]}`)
	_, errOut, code := showConfig(t, "--config", path)
	if code != exitError {
		t.Fatalf("exit = %d, want %d\n%s", code, exitError, errOut)
	}
	if !strings.Contains(errOut, "devices") {
		t.Errorf("stderr does not name the key: %q", errOut)
	}
}

// ------------------------------------------------------------- validation

// `brew services start` passes no arguments at all, so a config file alone
// has to satisfy watch's required settings. A held lock makes watch stop
// with exitLocked immediately after validation, which is how we observe that
// validation passed without ever starting the daemon.
func TestWatchPassesValidationWithConfigFileOnly(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)
	lockPath := filepath.Join(dir, "watch.lock")
	cfgDir := filepath.Join(dir, "karabiner-profile-manager")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(cfgDir, "config.json")
	body := `{
	  "externalProfile": "JIS",
	  "builtinProfile": "US",
	  "devices": ["1452:591"],
	  "karabinerCli": "` + filepath.Join(dir, "stub-karabiner-cli-does-not-exist") + `",
	  "lockFile": "` + lockPath + `"
	}`
	if err := os.WriteFile(cfgPath, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	held, err := acquireWatchLock(lockPath)
	if err != nil {
		t.Fatalf("acquireWatchLock: %v", err)
	}
	defer held.Release()

	var out, errOut bytes.Buffer
	if code := run([]string{"watch"}, &out, &errOut); code != exitLocked {
		t.Fatalf("exit = %d, want %d\n%s", code, exitLocked, errOut.String())
	}
	if !strings.Contains(errOut.String(), lockPath) {
		t.Fatalf("watch did not use the lock file from the config: %q", errOut.String())
	}
}

func TestMissingRequiredSettingsPointAtTheConfigFile(t *testing.T) {
	cfgPath := isolateConfig(t)
	var out, errOut bytes.Buffer
	code := run([]string{"once"}, &out, &errOut)
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut.String(), cfgPath) {
		t.Errorf("usage error does not name the config file: %q", errOut.String())
	}
	for _, want := range []string{"--external-profile", "--builtin-profile", "--device"} {
		if !strings.Contains(errOut.String(), want) {
			t.Errorf("usage error does not mention %s: %q", want, errOut.String())
		}
	}
}

// --------------------------------------------------------- source subcommands

// init/apply/capture take their paths from the same file.
func TestPathSettingsComeFromTheConfigFile(t *testing.T) {
	isolateConfig(t)
	dir := t.TempDir()
	common := filepath.Join(dir, "common.json")
	profiles := filepath.Join(dir, "profiles.json")
	karabiner := filepath.Join(dir, "karabiner.json")
	path := writeConfig(t, `{
	  "common": "`+common+`",
	  "profiles": "`+profiles+`",
	  "karabiner": "`+karabiner+`"
	}`)

	out, errOut, code := showConfig(t, "--config", path)
	if code != exitOK {
		t.Fatalf("exit = %d\n%s", code, errOut)
	}
	for key, want := range map[string]string{"common": common, "profiles": profiles, "karabiner": karabiner} {
		if v, s := configRow(t, out, key); v != want || s != srcConfig {
			t.Errorf("%s = %q from %q, want %q from config", key, v, s, want)
		}
	}

	// apply must actually read the paths the config named: the files do not
	// exist, so the error has to name the one from the config file.
	var aOut, aErr bytes.Buffer
	if code := run([]string{"apply", "--config", path}, &aOut, &aErr); code == exitOK {
		t.Fatalf("apply unexpectedly succeeded")
	}
	if !strings.Contains(aErr.String(), common) && !strings.Contains(aOut.String(), common) {
		t.Errorf("apply did not use the common path from the config: %q %q", aOut.String(), aErr.String())
	}
}

func TestConfigSubcommandTakesNoArguments(t *testing.T) {
	isolateConfig(t)
	_, _, code := showConfig(t, "extra")
	if code != exitUsage {
		t.Fatalf("exit = %d, want %d", code, exitUsage)
	}
}
