package main

import (
	"reflect"
	"testing"
)

// Fixtures observed on a real machine. "absent" properties are represented by
// the zero value, which is exactly how the IOKit reader reports them.
var (
	appleInternalKeyboard = Device{
		Product:          "Apple Internal Keyboard / Trackpad",
		BuiltIn:          true,
		Transport:        "FIFO",
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	touchBarUserDevice = Device{
		Product:          "TouchBarUserDevice",
		VendorID:         1452,
		ProductID:        34304,
		BuiltIn:          true,
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	karabinerVirtual593 = Device{
		Product:          "Karabiner DriverKit VirtualHIDKeyboard 1.8.0",
		VendorID:         1452,
		ProductID:        593,
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	karabinerVirtual591 = Device{
		Product:          "Karabiner DriverKit VirtualHIDKeyboard 1.8.0",
		VendorID:         1452,
		ProductID:        591,
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	realforce = Device{
		Product:          "REALFORCE 91 JP",
		VendorID:         2131,
		ProductID:        322,
		Transport:        "USB",
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	shortcutRemote = Device{
		Product:          "Shortcut Remote",
		VendorID:         10429,
		ProductID:        514,
		Transport:        "USB",
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
	usbReceiver = Device{
		Product:          "USB Receiver",
		VendorID:         1133,
		ProductID:        50475,
		Transport:        "USB",
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
	}
)

func allFixtures() []Device {
	return []Device{
		appleInternalKeyboard,
		touchBarUserDevice,
		karabinerVirtual593,
		karabinerVirtual591,
		realforce,
		shortcutRemote,
		usbReceiver,
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name      string
		device    Device
		candidate bool
		reason    string
	}{
		{"apple internal keyboard is built-in", appleInternalKeyboard, false, ReasonBuiltIn},
		{"touch bar is built-in", touchBarUserDevice, false, ReasonBuiltIn},
		{"karabiner virtual 593 is virtual", karabinerVirtual593, false, ReasonVirtual},
		{"karabiner virtual 591 is virtual", karabinerVirtual591, false, ReasonVirtual},
		{"realforce is a candidate", realforce, true, ReasonCandidate},
		{"shortcut remote is a candidate", shortcutRemote, true, ReasonCandidate},
		{"usb receiver is a candidate", usbReceiver, true, ReasonCandidate},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, reason := tc.device.Classify()
			if got != tc.candidate || reason != tc.reason {
				t.Fatalf("Classify() = (%t, %q), want (%t, %q)", got, reason, tc.candidate, tc.reason)
			}
		})
	}
}

// The virtual keyboard's ProductID changes on every profile switch (593 <->
// 591). Both IDs must be excluded for the same reason, or the switch loop
// comes back.
func TestVirtualKeyboardExcludedRegardlessOfProductID(t *testing.T) {
	for _, d := range []Device{karabinerVirtual593, karabinerVirtual591} {
		if d.IsCandidate() {
			t.Fatalf("virtual keyboard %s treated as a candidate", d.ID())
		}
	}
}

// The Transport rule alone must be enough, without relying on the product
// name, because the name is not guaranteed.
func TestMissingTransportIsExcludedWithoutNameHint(t *testing.T) {
	d := realforce
	d.Transport = ""
	if ok, reason := d.Classify(); ok || reason != ReasonVirtual {
		t.Fatalf("Classify() = (%t, %q), want (false, %q)", ok, reason, ReasonVirtual)
	}
}

// The product-name rule is the defensive second line: a device with a
// Transport but a Karabiner name is still excluded.
func TestKarabinerProductNameIsExcludedEvenWithTransport(t *testing.T) {
	d := karabinerVirtual593
	d.Transport = "USB"
	if ok, reason := d.Classify(); ok || reason != ReasonVirtual {
		t.Fatalf("Classify() = (%t, %q), want (false, %q)", ok, reason, ReasonVirtual)
	}
}

func TestCandidates(t *testing.T) {
	got := Candidates(allFixtures())
	want := []Device{realforce, shortcutRemote, usbReceiver}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Candidates() returned %d devices, want %d", len(got), len(want))
	}
}

func TestNonKeyboardsAreNotCandidates(t *testing.T) {
	mouse := Device{Product: "Some Mouse", VendorID: 1, ProductID: 2, Transport: "USB", PrimaryUsagePage: 1, PrimaryUsage: 2}
	if mouse.IsKeyboard() {
		t.Fatal("mouse reported as a keyboard")
	}
	if mouse.IsCandidate() {
		t.Fatal("mouse reported as a candidate")
	}
	if got := Keyboards([]Device{mouse}); len(got) != 0 {
		t.Fatalf("Keyboards() = %d entries, want 0", len(got))
	}
}

func TestAllowlistMatchesOnlyTheListedDevice(t *testing.T) {
	allow, err := NewAllowlist([]string{"2131:322"})
	if err != nil {
		t.Fatalf("NewAllowlist: %v", err)
	}
	devices := allFixtures()

	matched := allow.Matched(devices)
	if len(matched) != 1 || matched[0].ID() != "2131:322" {
		t.Fatalf("Matched() = %v, want exactly REALFORCE", matched)
	}
	if !allow.Present(devices) {
		t.Fatal("Present() = false, want true")
	}

	// A Logitech receiver or a tablet remote is a candidate but must never
	// trigger a switch on its own.
	for _, d := range []Device{shortcutRemote, usbReceiver} {
		if !d.IsCandidate() {
			t.Fatalf("%s should be a candidate", d.Product)
		}
		if allow.Matches(d) {
			t.Fatalf("%s must not match the allowlist", d.Product)
		}
	}
	if allow.Present([]Device{shortcutRemote, usbReceiver, karabinerVirtual591, appleInternalKeyboard}) {
		t.Fatal("Present() = true with no allowlisted device attached")
	}
}

func TestAllowlistDoesNotMatchExcludedDevices(t *testing.T) {
	// Even if a user allowlists the virtual keyboard's transient ID by
	// mistake, filtering must still exclude it.
	allow, err := NewAllowlist([]string{"1452:593", "1452:34304"})
	if err != nil {
		t.Fatalf("NewAllowlist: %v", err)
	}
	if allow.Present(allFixtures()) {
		t.Fatal("Present() = true for excluded devices")
	}
}

// ADVERSARIAL: the contract says excluding the virtual keyboard by ID
// reproduces the runaway-switch loop, because its ProductID changes on every
// profile switch. The fixtures only exercise the two IDs actually observed
// (593, 591); a real regression (e.g. matching literal ID values) would still
// pass those two cases while failing on any third ID. Probe a handful of
// arbitrary ProductIDs with the same absent-Transport signature to prove the
// exclusion is keyed on Transport, not on a whitelist/blacklist of IDs.
func TestVirtualKeyboardExcludedForAnyProductID(t *testing.T) {
	for _, pid := range []int{1, 100, 592, 594, 700, 999999, 0} {
		d := karabinerVirtual593
		d.ProductID = pid
		if d.IsCandidate() {
			t.Fatalf("virtual keyboard with ProductID %d treated as a candidate (Transport=%q)", pid, d.Transport)
		}
		if ok, reason := d.Classify(); ok || reason != ReasonVirtual {
			t.Fatalf("ProductID %d: Classify() = (%t, %q), want (false, %q)", pid, ok, reason, ReasonVirtual)
		}
	}
}

// ADVERSARIAL: same as above but also flips VendorID, and drops the
// "Karabiner" name so only the Transport rule (not the defensive product-name
// rule) can be doing the excluding. This directly targets an implementation
// that (incorrectly) special-cases specific vendor:product pairs instead of
// the absent-Transport rule.
func TestArbitraryKeyboardWithoutTransportIsExcludedByTransportAlone(t *testing.T) {
	d := Device{
		Product:          "Some Unknown Device",
		VendorID:         777,
		ProductID:        42,
		PrimaryUsagePage: 1,
		PrimaryUsage:     6,
		// Transport intentionally absent (zero value), Built-In absent.
	}
	if d.IsCandidate() {
		t.Fatal("device with no Transport property treated as a candidate")
	}
	if ok, reason := d.Classify(); ok || reason != ReasonVirtual {
		t.Fatalf("Classify() = (%t, %q), want (false, %q)", ok, reason, ReasonVirtual)
	}
}

func TestParseDeviceSpec(t *testing.T) {
	good := map[string]string{
		"2131:322":     "2131:322",
		" 1133:50475 ": "1133:50475",
		"0002131:0322": "2131:322",
	}
	for in, want := range good {
		got, err := ParseDeviceSpec(in)
		if err != nil {
			t.Fatalf("ParseDeviceSpec(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("ParseDeviceSpec(%q) = %q, want %q", in, got, want)
		}
	}
	bad := []string{"", "2131", "2131:", ":322", "0x853:322", "2131:322:1", "-1:322", "0:322", "2131:0", "abc:def"}
	for _, in := range bad {
		if got, err := ParseDeviceSpec(in); err == nil {
			t.Fatalf("ParseDeviceSpec(%q) = %q, want an error", in, got)
		}
	}
}
