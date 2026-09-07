package main

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Device is a snapshot of the properties this tool reads out of an
// IOHIDDevice IORegistry entry. Every field uses its zero value to mean
// "the property was absent", which matches the filtering rules: an absent
// VendorID and a VendorID of 0 are both disqualifying, an absent Built-In
// and a false Built-In both mean "not built in", and an absent Transport
// and an empty Transport are both disqualifying.
type Device struct {
	Product          string
	VendorID         int
	ProductID        int
	BuiltIn          bool
	Transport        string
	PrimaryUsagePage int
	PrimaryUsage     int
}

// Exclusion reasons, also used verbatim as the --list reason column.
const (
	ReasonCandidate = "candidate"
	ReasonBuiltIn   = "excluded: built-in"
	ReasonVirtual   = "excluded: virtual"
	ReasonNoIDs     = "excluded: no ids"
)

const (
	usagePageGenericDesktop = 1
	usageKeyboard           = 6
)

// IsKeyboard reports whether the device advertises itself as a keyboard on
// the GenericDesktop usage page. Non-keyboards are not interesting at all
// and are not even listed by --list.
func (d Device) IsKeyboard() bool {
	return d.PrimaryUsagePage == usagePageGenericDesktop && d.PrimaryUsage == usageKeyboard
}

// ID is the "vendor:product" identifier in decimal, as accepted by --device.
func (d Device) ID() string {
	return strconv.Itoa(d.VendorID) + ":" + strconv.Itoa(d.ProductID)
}

// Classify decides whether a keyboard is an external keyboard candidate and,
// when it is not, why not.
//
// The Transport rule is the load-bearing one: Karabiner's own virtual
// keyboard changes its ProductID on every profile switch, so excluding it by
// ID produces a switch loop. The virtual keyboard has no Transport property,
// while real USB/Bluetooth keyboards always do. The Product name check is a
// second, defensive line.
func (d Device) Classify() (bool, string) {
	switch {
	case d.BuiltIn:
		return false, ReasonBuiltIn
	case d.Transport == "" || strings.Contains(strings.ToLower(d.Product), "karabiner"):
		return false, ReasonVirtual
	case d.VendorID == 0 || d.ProductID == 0:
		return false, ReasonNoIDs
	default:
		return true, ReasonCandidate
	}
}

// IsCandidate reports whether the device is an external keyboard candidate.
func (d Device) IsCandidate() bool {
	if !d.IsKeyboard() {
		return false
	}
	ok, _ := d.Classify()
	return ok
}

// Keyboards returns only the devices that advertise themselves as keyboards.
func Keyboards(devices []Device) []Device {
	out := make([]Device, 0, len(devices))
	for _, d := range devices {
		if d.IsKeyboard() {
			out = append(out, d)
		}
	}
	return out
}

// Candidates returns the external keyboard candidates.
func Candidates(devices []Device) []Device {
	out := make([]Device, 0, len(devices))
	for _, d := range devices {
		if d.IsCandidate() {
			out = append(out, d)
		}
	}
	return out
}

// Allowlist is the set of "vendor:product" identifiers given with --device.
type Allowlist map[string]struct{}

// ParseDeviceSpec parses a "vendor:product" pair in decimal and returns it in
// canonical form.
func ParseDeviceSpec(s string) (string, error) {
	v, p, ok := strings.Cut(strings.TrimSpace(s), ":")
	if !ok {
		return "", fmt.Errorf("device %q: want \"vendor:product\" in decimal", s)
	}
	vid, err := strconv.Atoi(v)
	if err != nil || vid <= 0 {
		return "", fmt.Errorf("device %q: vendor id must be a positive decimal number", s)
	}
	pid, err := strconv.Atoi(p)
	if err != nil || pid <= 0 {
		return "", fmt.Errorf("device %q: product id must be a positive decimal number", s)
	}
	return strconv.Itoa(vid) + ":" + strconv.Itoa(pid), nil
}

// NewAllowlist builds an Allowlist from raw "vendor:product" specs.
func NewAllowlist(specs []string) (Allowlist, error) {
	a := make(Allowlist, len(specs))
	for _, s := range specs {
		id, err := ParseDeviceSpec(s)
		if err != nil {
			return nil, err
		}
		a[id] = struct{}{}
	}
	return a, nil
}

// Sorted returns the allowlist entries in a stable order.
func (a Allowlist) Sorted() []string {
	out := make([]string, 0, len(a))
	for id := range a {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

// Matches reports whether the device is a candidate AND is on the allowlist.
func (a Allowlist) Matches(d Device) bool {
	if !d.IsCandidate() {
		return false
	}
	_, ok := a[d.ID()]
	return ok
}

// Matched returns every device that is both a candidate and allowlisted.
func (a Allowlist) Matched(devices []Device) []Device {
	out := make([]Device, 0, len(devices))
	for _, d := range devices {
		if a.Matches(d) {
			out = append(out, d)
		}
	}
	return out
}

// Present reports whether at least one matched external keyboard is attached.
func (a Allowlist) Present(devices []Device) bool {
	for _, d := range devices {
		if a.Matches(d) {
			return true
		}
	}
	return false
}
