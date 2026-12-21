package cardownership

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
)

const maxConfigBytes = 1 << 20

// decodeStrictJSON decodes exactly one JSON object into target. Unknown
// fields, trailing data, an empty document, and non-object documents are
// rejected so a malformed mapping or ownership file fails closed.
func decodeStrictJSON(data []byte, target any, kind string) error {
	if len(data) > maxConfigBytes {
		return fmt.Errorf("cardownership: %s exceeds %d bytes", kind, maxConfigBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return fmt.Errorf("cardownership: %s is empty", kind)
	}
	if trimmed[0] != '{' {
		return fmt.Errorf("cardownership: %s must be one JSON object", kind)
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("cardownership: %s: %w", kind, err)
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return fmt.Errorf("cardownership: %s must contain one JSON object", kind)
		}
		return fmt.Errorf("cardownership: %s: %w", kind, err)
	}
	return nil
}

func readConfigFile(path, kind string) ([]byte, error) {
	if path == "" {
		return nil, fmt.Errorf("cardownership: %s path is empty", kind)
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("cardownership: open %s %s: %w", kind, path, err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, maxConfigBytes+1))
	if err != nil {
		return nil, fmt.Errorf("cardownership: read %s %s: %w", kind, path, err)
	}
	if len(data) > maxConfigBytes {
		return nil, fmt.Errorf("cardownership: %s %s exceeds %d bytes", kind, path, maxConfigBytes)
	}
	return data, nil
}
