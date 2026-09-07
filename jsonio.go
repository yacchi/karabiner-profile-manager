package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// The three rules that govern every byte this tool writes:
//
//  1. numbers are decoded with UseNumber, so `country_code: 45` stays the
//     integer 45 instead of round-tripping through float64,
//  2. HTML escaping is off, so Karabiner rule text is not mangled, and
//  3. output is 2-space indented with sorted object keys (Go's map
//     marshalling sorts) and array order preserved verbatim.

// decodeJSON unmarshals data into v, keeping numbers as json.Number.
func decodeJSON(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// Reject trailing garbage so a truncated/appended file is not silently
	// half-read.
	if _, err := dec.Token(); err != io.EOF {
		return fmt.Errorf("unexpected trailing data after the top-level JSON value")
	}
	return nil
}

// readJSONFile reads and decodes a JSON file.
func readJSONFile(path string, v any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := decodeJSON(data, v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// encodeJSON renders v in this tool's canonical form.
func encodeJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// writeFileAtomic writes data through a temp file in the SAME directory and
// renames it into place, so a reader never observes a half-written file.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	mode := os.FileMode(0o644)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	f, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(tmp, mode); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// writeJSONFileAtomic encodes v canonically and writes it atomically.
func writeJSONFileAtomic(path string, v any) error {
	data, err := encodeJSON(v)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, data)
}
