# karabiner-profile-manager

Switch [Karabiner-Elements](https://karabiner-elements.pqrs.org/) profiles
automatically when an external keyboard is connected or disconnected.

For anyone whose built-in and external keyboards are **different keyboard
types** — ANSI, ISO or JIS. Some combinations that hit this:

| Built-in | External | Who |
|---|---|---|
| ISO (German, French, Nordic, UK…) | ANSI | Europe — an ISO MacBook plus a US mechanical keyboard for programming |
| ANSI | JIS | Japan — a US-layout MacBook plus a JIS external |
| JIS | ANSI | Japan — the reverse |

Note this is about the physical **type**, not the language layout. A German
and a French keyboard are both ISO, so switching between those is handled by
macOS input sources and needs nothing from this tool.

## Why this is necessary

macOS remembers the keyboard type **per device**, so an ISO built-in and an
ANSI external normally coexist without any help.

Karabiner-Elements breaks that. Every keyboard it modifies is funnelled
through a *single* virtual HID keyboard, so macOS only ever sees one device
and the per-device type detection is lost. The keyboard type lives at
`virtual_hid_keyboard.keyboard_type_v2`, which is a **per-profile** setting —
Karabiner's own settings UI states it plainly:

> The keyboard type selected here will be used in Karabiner-Elements,
> regardless of the physical keyboard you're using.

There is no per-device override. So once your keyboards disagree on type you
need one profile per type, and you have to switch between them by hand every
time you dock or undock. This tool does that switching for you, on connect
and disconnect.

It does **not** solve using both keyboards *at the same time* — see
[Limitations](#limitations).

## How it works

* Watches the IORegistry with `IOServiceAddMatchingNotification`
  (`kIOMatchedNotification` / `kIOTerminatedNotification`), so a connect or
  disconnect is seen immediately.
* Also re-reads the IORegistry every 5 seconds as a safety net. A
  notification alone can be missed — for example when the keyboard is
  unplugged just before the lid closes — and the edge-triggered logic would
  then wait for the next physical change. One read costs well under a
  millisecond.
* On a confirmed change, runs `karabiner_cli --select-profile`.
* **Edge-triggered**: it acts only on a transition. If the profile it picks is
  not what you wanted, switch manually and your choice stands until the next
  physical connect or disconnect.

Reading the IORegistry does **not** require the *Input Monitoring* permission,
which is why this uses IOKit service notifications rather than `IOHIDManager`.
A LaunchAgent can run it with no TCC prompt.

## Install

Two supported paths. Pick **one per machine** — running the daemon from both
at once means two watchers, which is the failure this tool guards against.

| | Use when |
|---|---|
| [Homebrew](#homebrew) | You just want the tool. Prebuilt, no toolchain needed |
| [Nix flake](#nix-flake) | You already manage your machine with Nix and want this pinned alongside everything else |

The Nix path builds from source rather than repackaging the Homebrew binary,
which is the normal shape for a Go program in Nix and takes a few seconds. It
also does not need the Xcode Command Line Tools, since nixpkgs supplies the
SDK.

### Homebrew

```sh
brew install yacchi/tap/karabiner-profile-manager
```

Then write a config file and start it as a service:

```sh
karabiner-profile-manager list   # find your device IDs

mkdir -p ~/.config/karabiner-profile-manager
cat > ~/.config/karabiner-profile-manager/config.json <<'JSON'
{
  "externalProfile": "JIS",
  "builtinProfile": "US",
  "devices": ["2131:322"]
}
JSON

brew services start karabiner-profile-manager
```

`karabiner-profile-manager config` prints the effective settings and where
each one came from — start there if the service does not behave.

### Nix flake

```nix
{
  inputs.karabiner-profile-manager.url = "github:yacchi/karabiner-profile-manager";

  # in your home-manager configuration:
  imports = [ inputs.karabiner-profile-manager.homeModules.default ];

  services.karabiner-profile-manager = {
    enable = true;
    # Profile names are whatever you called them in Karabiner.
    externalProfile = "JIS";    # e.g. "ANSI" if that is your external type
    builtinProfile  = "US";
    devices = [ "2131:322" ];   # see "Finding your device IDs"

    # Absolute paths to the real files in your configuration repository.
    # Not Nix path literals: `capture` writes these back, and a /nix/store
    # copy is read-only.
    commonFile   = "/Users/you/dotfiles/karabiner/profile-common.json";
    profilesFile = "/Users/you/dotfiles/karabiner/profiles.json";
  };
}
```

### From source


```sh
go build -o karabiner-profile-manager .
```

Then run it from a LaunchAgent with `RunAtLoad` and `KeepAlive` set.

## Finding your device IDs

```sh
karabiner-profile-manager list
```

`--device` is **required**, and that is deliberate. On a real machine a
surprising number of things enumerate as keyboards:

| Device | ID | What it actually is |
|---|---|---|
| `REALFORCE 91 JP` | `2131:322` | the actual external keyboard |
| `USB Receiver` | `1133:50475` | a Logitech receiver — present even with only a mouse paired |
| `Shortcut Remote` | `10429:514` | an XP-Pen tablet shortcut remote |
| `TouchBarUserDevice` | `1452:34304` | the Touch Bar |

"Any external keyboard" would match all four and switch profiles constantly.
An explicit allowlist is the only safe default.

## Configuration model

Karabiner keeps every profile in a single `karabiner.json`. For a mixed-layout
setup the profiles must be **identical except for the keyboard type**, which
means hand-editing the same rule in N places and drifting the moment you
forget one. That file also mixes configuration you want to share between
machines with state that is purely local.

This tool splits it into three files, separated by **who writes them**:

| File | Written by | Holds |
|---|---|---|
| `profile-common.json` | `init` / `capture` | The body shared by every profile: `simple_modifications`, `complex_modifications`, `fn_function_keys`, `devices` |
| `profiles.json` | `init` / `capture` | Per-profile differences only: `name` and `virtual_hid_keyboard` |
| `karabiner.json` | `apply` (and Karabiner) | The generated result. Also holds `selected`. **Not** synced |

Each file has exactly one writer, so nothing races anything else.

```
profile-common.json ─┐                        ┌─→ capture ─→ profile-common.json
                     ├─→ apply ─→ karabiner.json                profiles.json
profiles.json      ──┘                  ↑
                                    GUI edits
```

### You never write Karabiner's internal values

`virtual_hid_keyboard` holds things like
`{"keyboard_type_v2": "jis", "country_code": 45}`. Nobody should have to know
what `45` means, so this tool never asks you to type it — it only ever carries
through values Karabiner itself produced.

Bootstrap from the config you already have:

```sh
karabiner-profile-manager init
```

To add a profile later, create it in **Karabiner's own settings UI** — the one
place that shows human-readable labels like *ANSI (North America, most of Asia
and others)* — then pull it in:

```sh
karabiner-profile-manager capture
```

### GUI edits are never silently discarded

`apply` compares `karabiner.json` against the source files first. If you have
edited Karabiner through its UI and not captured it yet, `apply` **refuses and
changes nothing**:

```
local changes detected in karabiner.json.
run `capture` to keep them, or `apply --force` to discard them.
```

It exits with status `3` in that case, which is how the home-manager
activation hook tells "you have uncaptured edits" apart from a real error.

`apply` also preserves the selected profile by name and skips writing entirely
when nothing changed — every write makes Karabiner reload its configuration.

### With Nix

The home-manager module holds the two source files in your configuration
repository and runs `apply` at activation. It deliberately exposes **no**
options for keyboard types or profile variants: those come from `capture`, not
from you.

Note that `karabiner.json` must stay a real, writable file. Do not place it
with `home.file` or `xdg.configFile` — a read-only symlink into `/nix/store`
breaks profile switching, because Karabiner writes that file itself.

## Configuration file

Every flag can also come from a config file, which is what makes
`brew services` work — it starts the daemon with no arguments.

Default location: `$XDG_CONFIG_HOME/karabiner-profile-manager/config.json`,
falling back to `~/.config/karabiner-profile-manager/config.json`. Override
with `--config`.

```json
{
  "externalProfile": "JIS",
  "builtinProfile": "US",
  "devices": ["2131:322"],
  "debounce": "1s",
  "settle": "3s",
  "switchOnStartup": true,
  "guardMax": 5,
  "guardWindow": "1m",
  "guardPause": "5m"
}
```

**Precedence: a flag you actually typed > the config file > the built-in
default.** "Actually typed" is decided by which flags were present on the
command line, so `--switch-on-startup=false` and `--guard-max 0` override the
config exactly like any other value.

Unknown keys are a hard error rather than being ignored. Writing `"device"`
instead of `"devices"` would otherwise leave the allowlist empty, and an empty
allowlist matches every keyboard-like device — which is how this tool once
locked a machine out of its own keyboard (see below).

A missing config file at the default path is fine. A path you passed
explicitly with `--config` that does not exist is an error, as is malformed
JSON or an unparseable duration.

## Command reference

```
karabiner-profile-manager watch    [flags]   run as a daemon
karabiner-profile-manager once     [flags]   evaluate once, switch, exit
karabiner-profile-manager list               list keyboards, exit
karabiner-profile-manager init     [flags]   bootstrap the source files from karabiner.json
karabiner-profile-manager apply    [flags]   compose the source files into karabiner.json
karabiner-profile-manager capture  [flags]   extract the source files back out of karabiner.json
karabiner-profile-manager version
karabiner-profile-manager config              print the effective settings and where each came from
```

`--config <path>` overrides the config file location for any subcommand that
reads settings.

`list` takes no required flags — it is how you discover device IDs before you
can write `--device` anywhere.

### `watch` and `once`

| Flag | Default | Meaning |
|---|---|---|
| `--external-profile` | *required* | Profile to use when a matched keyboard is present |
| `--builtin-profile` | *required* | Profile to use when it is absent |
| `--device` | *required* | Target `vendor:product` (decimal). Repeatable |
| `--karabiner-cli` | auto-detect | Path to `karabiner_cli`. Unset: the app bundle (Karabiner-Elements 17+), then `/Library/Application Support/org.pqrs/Karabiner-Elements/bin` (older) |
| `--debounce` | `1s` | How long a state must hold before it is accepted |
| `--settle` | `3s` | Ignore events for this long after switching |
| `--switch-on-startup` | `true` | Match reality once at startup |
| `--guard-max` | `5` | Trip the circuit breaker above this many switches per window |
| `--guard-window` | `1m` | Guard observation window |
| `--guard-pause` | `5m` | How long to pause once tripped |
| `--lock-file` | `~/.local/state/karabiner-profile-manager/watch.lock` | `watch` only. Single-instance lock |

### `init`, `apply` and `capture`

| Flag | Default | Meaning |
|---|---|---|
| `--common` | `~/.config/karabiner-profile-manager/profile-common.json` | The shared profile body |
| `--profiles` | `~/.config/karabiner-profile-manager/profiles.json` | The per-profile variants |
| `--karabiner` | `~/.config/karabiner/karabiner.json` | The generated file Karabiner reads |
| `--dry-run` | | Print what would change and write nothing |

`init` additionally takes `--from-profile <name>`, to pick which profile is
authoritative when the existing profiles are not identical, and `--force`, to
overwrite existing source files. `apply` takes `--force`, to discard
uncaptured GUI edits.

### Exit codes

| Code | Meaning |
|---|---|
| `0` | Success, including "already up to date" |
| `1` | Runtime error |
| `2` | Usage error |
| `3` | `apply` refused because of uncaptured local changes |
| `4` | `watch` refused because another instance is already running |

Status `3` is what lets an automated hook tell "you have uncaptured edits"
apart from a genuine failure.

## Implementation notes

These things will bite anyone writing this themselves. They are the reason
this repository exists.

### Karabiner's virtual keyboard changes its ProductID on every switch

Observed: `1452:593` before a profile switch, `1452:591` after.

If you exclude the virtual keyboard by ID, switching the profile produces a
"new" keyboard, which looks like an external device being plugged in, which
triggers another switch. This is self-sustaining. An early version of this
tool flipped profiles **about 150 times in 9 minutes**.

Exclude it by the absence of a `Transport` property instead — real USB and
Bluetooth keyboards always have one, the virtual device never does.

### Two watchers will lock up the machine

`watch` takes an exclusive `flock` and refuses to start (exit `4`) if another
instance holds it. This is a safety feature, not tidiness.

An earlier version had no such guard, and three instances ended up running at
once. Each is edge-triggered, so each read the others' profile switches as new
device events and switched back — the profile flipped roughly every ten
seconds. Every switch makes Karabiner reload its configuration and re-register
its virtual HID keyboard, and since **all** keyboard input passes through that
virtual keyboard, the machine stopped accepting keystrokes entirely. It could
not be recovered without a reboot.

The lock is advisory `flock`, not a PID file: the kernel drops it when the
holding process dies, so a crashed daemon never leaves a lock that blocks the
next start.

### The device list goes empty during a switch

For roughly a second while Karabiner restarts its virtual keyboard, the
registry reports no keyboards at all. Without debouncing, that reads as "the
external keyboard was unplugged" and causes a spurious switch back. Require a
state to hold before acting on it.

### `karabiner_cli` can hang instead of exiting

Observed with Karabiner-Elements 17.0.0: `karabiner_cli` finished its work and
then waited forever on one of its own threads while exiting. It is rare, but
waiting for it without a limit froze the daemon for days, and no connect or
disconnect was handled in the meantime.

Each call is therefore killed after 10 seconds, and a switch is retried for
about a minute. Every retry first asks which profile is active, since a call
that hung while exiting has usually done its job already.

### `~/Library/CloudStorage` is unreadable from a LaunchAgent

If your dotfiles are synced through Dropbox/iCloud and `~/.config/karabiner`
is a symlink into `~/Library/CloudStorage`, a LaunchAgent cannot read it —
TCC denies it with `Operation not permitted` (exit 126), with no consent
prompt, even though your interactive shell and Karabiner itself can read the
same path. Keep anything a LaunchAgent must read outside of that tree.

Related: `karabiner.json` records the *selected profile*, so if that file is
inside a synced folder, every automatic switch triggers a sync and can produce
conflict copies across machines.

## Reporting a problem

Include the output of:

```sh
karabiner-profile-manager version
karabiner-profile-manager config
karabiner-profile-manager list
```

`version` reports the commit and which path built it (`release`, `nix` or
`source`), which is what makes a report actionable — a version string alone
can drift, a commit cannot. `config` shows the effective settings and where
each came from, and `list` shows what the machine actually enumerates as a
keyboard.

If profiles are switching unexpectedly, the log is the fastest evidence:
`brew services` writes it under Homebrew's `var/log`, and a launchd agent
writes wherever its plist points.

## Limitations

**Simultaneous use is not solved.** Only one keyboard type can be active at a
time, so if you type on both keyboards while both are connected, one of them
will produce the wrong symbols. Switching on connect/disconnect helps only if
you use one keyboard at a time.

Making both correct at once requires a different approach: pin the keyboard
type to one layout and translate the other keyboard's symbol keys with
`device_if` complex modifications. That is out of scope here.

## License

MIT
