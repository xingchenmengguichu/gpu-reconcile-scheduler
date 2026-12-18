package topology

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// MarshalJSON writes the stable string label for a link class.
func (c LinkClass) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.String())
}

// UnmarshalJSON accepts either the string labels "pcie"/"nvlink" or the
// historical integer values 1/2. Unknown, zero, or malformed classes are
// rejected so a typo cannot silently disable a declared link.
func (c *LinkClass) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return fmt.Errorf("%w: empty link class", ErrInvalidLink)
	}
	if text[0] == '"' {
		var label string
		if err := json.Unmarshal(data, &label); err != nil {
			return fmt.Errorf("%w: link class: %v", ErrInvalidLink, err)
		}
		switch label {
		case "pcie":
			*c = LinkPCIe
		case "nvlink":
			*c = LinkNVLink
		default:
			return fmt.Errorf("%w: unknown link class %q", ErrInvalidLink, label)
		}
		return nil
	}
	var value uint8
	if err := json.Unmarshal(data, &value); err != nil {
		return fmt.Errorf("%w: link class: %v", ErrInvalidLink, err)
	}
	class := LinkClass(value)
	if !class.Valid() {
		return fmt.Errorf("%w: invalid link class %d", ErrInvalidLink, value)
	}
	*c = class
	return nil
}

// DecodeSpec strictly decodes a JSON topology declaration and validates it
// with the same bounds, hierarchy, and link rules as New. Unknown fields,
// duplicate object keys (including case-only duplicates), trailing values,
// malformed types, and oversized input are rejected. It returns the validated
// Spec; callers can pass it directly to New to compile an immutable Topology.
func DecodeSpec(data []byte) (Spec, error) {
	if len(data) > MaxSpecBytes {
		return Spec{}, fmt.Errorf("%w: %d bytes exceed %d", ErrLimitExceeded, len(data), MaxSpecBytes)
	}
	if err := rejectDuplicateJSONKeys(data); err != nil {
		return Spec{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	var spec Spec
	if err := decoder.Decode(&spec); err != nil {
		return Spec{}, fmt.Errorf("%w: decode JSON: %w", ErrInvalidSpec, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return Spec{}, fmt.Errorf("%w: topology file must contain one JSON object", ErrInvalidSpec)
		}
		return Spec{}, fmt.Errorf("%w: decode trailing data: %w", ErrInvalidSpec, err)
	}
	if _, err := New(spec); err != nil {
		return Spec{}, err
	}
	return spec, nil
}

// LoadSpec reads and strictly validates a topology JSON file. The file is size
// bounded before decoding so an oversized declaration cannot exhaust memory.
func LoadSpec(path string) (Spec, error) {
	if strings.TrimSpace(path) == "" {
		return Spec{}, fmt.Errorf("%w: topology file path is empty", ErrInvalidRequest)
	}
	file, err := os.Open(path)
	if err != nil {
		return Spec{}, err
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, MaxSpecBytes+1))
	if err != nil {
		return Spec{}, err
	}
	if len(data) > MaxSpecBytes {
		return Spec{}, fmt.Errorf("%w: topology file exceeds %d bytes", ErrLimitExceeded, MaxSpecBytes)
	}
	return DecodeSpec(data)
}

// rejectDuplicateJSONKeys walks the token stream and rejects duplicate keys in
// any object. Keys are compared case-insensitively because encoding/json
// matches struct fields that way; this also catches fields that would collide.
func rejectDuplicateJSONKeys(data []byte) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := scanJSONValue(decoder, 0); err != nil {
		return err
	}
	if _, err := decoder.Token(); err != io.EOF {
		if err == nil {
			return fmt.Errorf("%w: trailing JSON value", ErrInvalidSpec)
		}
		return fmt.Errorf("%w: trailing data: %v", ErrInvalidSpec, err)
	}
	return nil
}

func scanJSONValue(decoder *json.Decoder, depth int) error {
	if depth > 64 {
		return fmt.Errorf("%w: JSON nesting exceeds 64 levels", ErrInvalidSpec)
	}
	token, err := decoder.Token()
	if err != nil {
		return fmt.Errorf("%w: invalid JSON: %v", ErrInvalidSpec, err)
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
				return fmt.Errorf("%w: invalid JSON object: %v", ErrInvalidSpec, err)
			}
			key, ok := keyToken.(string)
			if !ok {
				return fmt.Errorf("%w: JSON object key is not a string", ErrInvalidSpec)
			}
			normalized := strings.ToLower(key)
			if _, duplicate := seen[normalized]; duplicate {
				return fmt.Errorf("%w: duplicate JSON key %q", ErrInvalidSpec, key)
			}
			seen[normalized] = struct{}{}
			if err := scanJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("%w: invalid JSON object: %v", ErrInvalidSpec, err)
		}
		if end != json.Delim('}') {
			return fmt.Errorf("%w: malformed JSON object", ErrInvalidSpec)
		}
	case '[':
		for decoder.More() {
			if err := scanJSONValue(decoder, depth+1); err != nil {
				return err
			}
		}
		end, err := decoder.Token()
		if err != nil {
			return fmt.Errorf("%w: invalid JSON array: %v", ErrInvalidSpec, err)
		}
		if end != json.Delim(']') {
			return fmt.Errorf("%w: malformed JSON array", ErrInvalidSpec)
		}
	default:
		return fmt.Errorf("%w: unexpected JSON delimiter %q", ErrInvalidSpec, delim)
	}
	return nil
}
