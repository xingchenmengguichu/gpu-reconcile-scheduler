package model

import (
	"fmt"
	"strings"
)

// DeviceIdentity returns the canonical lease identity for a pool/device pair.
// Pool and device identifiers must each be non-empty printable tokens without
// whitespace or a slash. When poolID is empty, deviceID is returned unchanged
// for legacy callers.
func DeviceIdentity(poolID, deviceID string) (string, error) {
	if deviceID == "" {
		return "", fmt.Errorf("device identity is empty")
	}
	if strings.ContainsAny(deviceID, "/ \t\r\n") {
		return "", fmt.Errorf("device id %q must not contain a slash or whitespace", deviceID)
	}
	if poolID == "" {
		return deviceID, nil
	}
	if strings.ContainsAny(poolID, "/ \t\r\n") {
		return "", fmt.Errorf("pool id %q must not contain a slash or whitespace", poolID)
	}
	return poolID + "/" + deviceID, nil
}

// ParseDeviceIdentity splits a canonical pool/device identity. A bare device
// ID is accepted as (pool="", device=id). Identities with more than one slash
// or an empty component are rejected.
func ParseDeviceIdentity(identity string) (poolID, deviceID string, ok bool) {
	if identity == "" || strings.ContainsAny(identity, " \t\r\n") {
		return "", "", false
	}
	if !strings.Contains(identity, "/") {
		return "", identity, true
	}
	parts := strings.Split(identity, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}
