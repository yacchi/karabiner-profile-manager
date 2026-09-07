package main

import (
	"fmt"
	"reflect"
)

// commonFields are the profile keys that must be identical across every
// profile, and therefore live in profile-common.json.
var commonFields = []string{
	"complex_modifications",
	"devices",
	"fn_function_keys",
	"simple_modifications",
}

// variantFields are the per-profile keys that live in profiles.json.
// `selected` is deliberately absent: it is machine-local state and stays in
// karabiner.json only.
var variantFields = []string{"name", "virtual_hid_keyboard"}

// object is a decoded JSON object. Everything is carried verbatim; this tool
// never invents or rewrites Karabiner's internal values.
type object = map[string]any

// karabinerConfig is a decoded karabiner.json.
type karabinerConfig struct {
	// root is the whole document, including keys such as "global" that this
	// tool does not manage but must never destroy.
	root     object
	profiles []object
}

func parseKarabiner(v any) (*karabinerConfig, error) {
	root, ok := v.(object)
	if !ok {
		return nil, fmt.Errorf("top-level value is not a JSON object")
	}
	cfg := &karabinerConfig{root: root}
	raw, ok := root["profiles"]
	if !ok {
		return nil, fmt.Errorf(`no "profiles" key`)
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf(`"profiles" is not an array`)
	}
	for i, p := range list {
		obj, ok := p.(object)
		if !ok {
			return nil, fmt.Errorf("profiles[%d] is not a JSON object", i)
		}
		cfg.profiles = append(cfg.profiles, obj)
	}
	return cfg, nil
}

func readKarabiner(path string) (*karabinerConfig, error) {
	var v any
	if err := readJSONFile(path, &v); err != nil {
		return nil, err
	}
	cfg, err := parseKarabiner(v)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return cfg, nil
}

// profileName returns the profile's name, or "" when it has none.
func profileName(p object) string {
	if s, ok := p["name"].(string); ok {
		return s
	}
	return ""
}

// names lists the profile names in file order.
func (c *karabinerConfig) names() []string {
	out := make([]string, 0, len(c.profiles))
	for _, p := range c.profiles {
		out = append(out, profileName(p))
	}
	return out
}

// selectedProfile returns the profile Karabiner currently has selected.
func (c *karabinerConfig) selectedProfile() (object, bool) {
	for _, p := range c.profiles {
		if b, ok := p["selected"].(bool); ok && b {
			return p, true
		}
	}
	return nil, false
}

// commonOf extracts the shared body of a profile. Absent keys stay absent.
func commonOf(p object) object {
	out := object{}
	for _, k := range commonFields {
		if v, ok := p[k]; ok {
			out[k] = v
		}
	}
	return out
}

// variantOf extracts the per-profile part of a profile. A profile with no
// virtual_hid_keyboard simply omits the key.
func variantOf(p object) object {
	out := object{}
	for _, k := range variantFields {
		if v, ok := p[k]; ok {
			out[k] = v
		}
	}
	return out
}

// jsonEqual compares two decoded JSON values. Both sides come from
// UseNumber decoding, so numbers compare as their literal text and a
// meaningless 45 vs 45.0 difference is reported rather than hidden.
// withoutFalseSelected returns root with any explicit `"selected": false`
// removed from each profile. Karabiner omits the key rather than writing
// false, but a config produced by hand or by an older version may spell it
// out; normalising both sides keeps apply idempotent across either spelling.
func withoutFalseSelected(root any) any {
	m, ok := root.(object)
	if !ok {
		return root
	}
	profiles, ok := m["profiles"].([]any)
	if !ok {
		return root
	}
	out := object{}
	for k, v := range m {
		out[k] = v
	}
	cleaned := make([]any, 0, len(profiles))
	for _, p := range profiles {
		po, ok := p.(object)
		if !ok {
			cleaned = append(cleaned, p)
			continue
		}
		if b, isBool := po["selected"].(bool); isBool && !b {
			cp := object{}
			for k, v := range po {
				if k != "selected" {
					cp[k] = v
				}
			}
			cleaned = append(cleaned, cp)
			continue
		}
		cleaned = append(cleaned, po)
	}
	out["profiles"] = cleaned
	return out
}

func jsonEqual(a, b any) bool { return reflect.DeepEqual(a, b) }

// differingCommonFields lists the common fields in which a and b differ.
func differingCommonFields(a, b object) []string {
	var out []string
	for _, k := range commonFields {
		av, aok := a[k]
		bv, bok := b[k]
		if aok != bok || !jsonEqual(av, bv) {
			out = append(out, k)
		}
	}
	return out
}

// ---------------------------------------------------------------- sources

// sourceProfiles is the decoded profiles.json: per-profile variants only.
type sourceProfiles []object

func readCommon(path string) (object, error) {
	var v any
	if err := readJSONFile(path, &v); err != nil {
		return nil, err
	}
	obj, ok := v.(object)
	if !ok {
		return nil, fmt.Errorf("%s: top-level value is not a JSON object", path)
	}
	return obj, nil
}

func readProfiles(path string) (sourceProfiles, error) {
	var v any
	if err := readJSONFile(path, &v); err != nil {
		return nil, err
	}
	list, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("%s: top-level value is not a JSON array", path)
	}
	out := make(sourceProfiles, 0, len(list))
	for i, e := range list {
		obj, ok := e.(object)
		if !ok {
			return nil, fmt.Errorf("%s: entry %d is not a JSON object", path, i)
		}
		out = append(out, obj)
	}
	return out, nil
}

// validate enforces: non-empty, every entry has a non-empty name, names
// unique.
func (s sourceProfiles) validate(path string) error {
	if len(s) == 0 {
		return fmt.Errorf("%s: must contain at least one profile", path)
	}
	seen := map[string]int{}
	for i, p := range s {
		name := profileName(p)
		if name == "" {
			return fmt.Errorf("%s: entry %d has no non-empty %q", path, i, "name")
		}
		if first, dup := seen[name]; dup {
			return fmt.Errorf("%s: duplicate profile name %q (entries %d and %d)", path, name, first, i)
		}
		seen[name] = i
	}
	return nil
}

func (s sourceProfiles) names() []string {
	out := make([]string, 0, len(s))
	for _, p := range s {
		out = append(out, profileName(p))
	}
	return out
}

// variants normalises the source entries down to exactly the variant keys.
func (s sourceProfiles) variants() []object {
	out := make([]object, 0, len(s))
	for _, p := range s {
		out = append(out, variantOf(p))
	}
	return out
}

// compose builds the karabiner.json document from the source files.
//
// Keys this tool does not manage are carried through from the existing
// document (top level, e.g. "global") and from the existing same-named
// profile, so composing never destroys state Karabiner owns.
func compose(common object, variants []object, existing *karabinerConfig, selectedName string) object {
	root := object{}
	byName := map[string]object{}
	if existing != nil {
		for k, v := range existing.root {
			if k == "profiles" {
				continue
			}
			root[k] = v
		}
		for _, p := range existing.profiles {
			if n := profileName(p); n != "" {
				if _, dup := byName[n]; !dup {
					byName[n] = p
				}
			}
		}
	}

	managed := map[string]bool{"selected": true}
	for _, k := range commonFields {
		managed[k] = true
	}
	for _, k := range variantFields {
		managed[k] = true
	}

	profiles := make([]any, 0, len(variants))
	for _, v := range variants {
		name := profileName(v)
		p := object{}
		if prev, ok := byName[name]; ok {
			for k, val := range prev {
				if !managed[k] {
					p[k] = val
				}
			}
		}
		for k, val := range common {
			p[k] = val
		}
		for _, k := range variantFields {
			if val, ok := v[k]; ok {
				p[k] = val
			}
		}
		// Karabiner omits "selected" entirely when it is false. Match that
		// convention: otherwise every file Karabiner rewrites compares unequal
		// to what compose produces, and apply loses its idempotency.
		if name == selectedName {
			p["selected"] = true
		}
		profiles = append(profiles, p)
	}
	root["profiles"] = profiles
	return root
}

// selectionFor decides which profile name ends up selected: the previously
// selected one if it still exists, otherwise the first.
func selectionFor(existing *karabinerConfig, names []string) string {
	if len(names) == 0 {
		return ""
	}
	if existing != nil {
		if p, ok := existing.selectedProfile(); ok {
			prev := profileName(p)
			for _, n := range names {
				if n == prev {
					return n
				}
			}
		}
	}
	return names[0]
}

// ------------------------------------------------------------------ diffs

// stringsDiff returns the elements of b missing from a (added) and the
// elements of a missing from b (removed), order preserved.
func stringsDiff(a, b []string) (added, removed []string) {
	inA := map[string]int{}
	for _, s := range a {
		inA[s]++
	}
	inB := map[string]int{}
	for _, s := range b {
		inB[s]++
	}
	for _, s := range b {
		if inA[s] == 0 {
			added = append(added, s)
			inA[s] = -1
		}
	}
	for _, s := range a {
		if inB[s] == 0 {
			removed = append(removed, s)
			inB[s] = -1
		}
	}
	return added, removed
}

// arrayAt returns the JSON array stored under key, or nil.
func arrayAt(o object, key string) []any {
	if o == nil {
		return nil
	}
	if a, ok := o[key].([]any); ok {
		return a
	}
	return nil
}

// canonicalStrings renders each element of a JSON array canonically so that
// set arithmetic over the elements is possible.
func canonicalStrings(items []any) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		b, err := encodeJSON(it)
		if err != nil {
			out = append(out, fmt.Sprintf("%v", it))
			continue
		}
		out = append(out, string(b))
	}
	return out
}

// rulesOf returns complex_modifications.rules of a common body.
func rulesOf(common object) []any {
	cm, _ := common["complex_modifications"].(object)
	return arrayAt(cm, "rules")
}
