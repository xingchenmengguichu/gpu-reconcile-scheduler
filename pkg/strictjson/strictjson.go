// Package strictjson decodes one JSON value with fail-closed rules shared by
// the service's configuration, snapshot, and request parsers: duplicate object
// keys are rejected at every nesting level, unknown struct fields are rejected,
// and trailing values or garbage are rejected. Key comparison is
// case-insensitive because encoding/json matches struct fields that way, so
// case-only duplicates would otherwise silently overwrite each other.
package strictjson

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Decode limits keep a hostile or malformed document from exhausting the stack
// or being decoded with ambiguous field precedence.
const maxNestingDepth = 64

var (
	// ErrDuplicateKey reports a repeated object key (including a case-only
	// duplicate such as "nodes" and "Nodes") in the same JSON object.
	ErrDuplicateKey = errors.New("strictjson: duplicate JSON key")
	// ErrEmpty reports an empty or whitespace-only input document.
	ErrEmpty = errors.New("strictjson: JSON input is empty")
	// ErrMultipleValues reports more than one top-level JSON value.
	ErrMultipleValues = errors.New("strictjson: JSON input must contain one JSON object")
)

// Validate checks that data contains exactly one syntactically valid JSON
// value and that no object in it repeats a key. It does not apply struct
// field rules; Decode does both.
func Validate(data []byte) error {
	if len(bytes.TrimSpace(data)) == 0 {
		return ErrEmpty
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return ErrMultipleValues
		}
		return fmt.Errorf("strictjson: trailing data: %w", err)
	}
	return nil
}

// Decode validates duplicate keys and trailing input, then decodes exactly one
// JSON value into dst with unknown fields rejected. It returns ErrEmpty for an
// empty document, ErrDuplicateKey for duplicate object keys, and
// ErrMultipleValues when more than one top-level value is present.
func Decode(data []byte, dst any) error {
	if err := Validate(data); err != nil {
		return err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		if errors.Is(err, io.EOF) {
			return ErrEmpty
		}
		return err
	}
	return nil
}

func scanValue(decoder *json.Decoder, depth int) error {
	if depth > maxNestingDepth {
		return fmt.Errorf("strictjson: JSON nesting exceeds %d levels", maxNestingDepth)
	}
	token, err := decoder.Token()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return ErrEmpty
		}
		return fmt.Errorf("strictjson: invalid JSON: %w", err)
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		seen := make(map[string]struct{})
		for decoder.More() {
			keyToken, err := decoder.Token()
			if err != nil {
				return fmt.Errorf("strictjson: invalid JSON object: %w", err)
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("strictjson: JSON object key is not a string")
			}
			normalized := strings.ToLower(key)
			if _, duplicate := seen[normalized]; duplicate {
				return fmt.Errorf("%w: %q", ErrDuplicateKey, key)
			}
			seen[normalized] = struct{}{}
			if err := scanValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("strictjson: invalid JSON object: %w", err)
		}
		if end != json.Delim('}') {
			return fmt.Errorf("strictjson: malformed JSON object")
		}
	case '[':
		for decoder.More() {
			if err := scanValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("strictjson: invalid JSON array: %w", err)
		}
		if end != json.Delim(']') {
			return fmt.Errorf("strictjson: malformed JSON array")
		}
	default:
		return fmt.Errorf("strictjson: unexpected JSON delimiter %q", delim)
	}
	return nil
}
