package deviceprovider

import (
	"fmt"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	attributeUUID           = "uuid"
	attributePCIAddress     = "pci_address"
	attributeModel          = "model"
	attributeDeviceID       = "device_id"
	attributeCardID         = "card_id"
	attributePartitionID    = "partition_id"
	attributeForm           = "form"
	attributeMIGProfile     = "mig_profile"
	attributeMIGDevice      = "mig_device"
	attributeParentCardID   = "parent_card_id"
	attributeParentDeviceID = "parent_device_id"
	attributeParentUUID     = "parent_uuid"

	maxAttributeDomainBytes = 253
	maxAttributeLabelBytes  = 63
	maxAttributeValueBytes  = 512
)

// ValidateAttributeDomain validates a provider-neutral attribute domain token.
// The token becomes the left side of qualified keys "<domain>/<attribute>" and
// uses the lowercase DNS-subdomain token shape: dot-separated labels, each
// 1..63 bytes of lowercase ASCII letters, digits, or '-', starting and ending
// with a letter or digit. Empty tokens, uppercase letters, slashes, whitespace,
// underscores, empty labels, and leading or trailing hyphens are rejected.
func ValidateAttributeDomain(domain string) error {
	if domain == "" {
		return fmt.Errorf("deviceprovider: attribute domain is required")
	}
	if len(domain) > maxAttributeDomainBytes {
		return fmt.Errorf("deviceprovider: attribute domain exceeds %d bytes", maxAttributeDomainBytes)
	}
	for _, label := range strings.Split(domain, ".") {
		if len(label) == 0 || len(label) > maxAttributeLabelBytes {
			return fmt.Errorf("deviceprovider: attribute domain %q has an invalid label", domain)
		}
		if !isLowerAlphaNumeric(label[0]) || !isLowerAlphaNumeric(label[len(label)-1]) {
			return fmt.Errorf("deviceprovider: attribute domain %q labels must start and end with a letter or digit", domain)
		}
		for i := 0; i < len(label); i++ {
			if isLowerAlphaNumeric(label[i]) || label[i] == '-' {
				continue
			}
			return fmt.Errorf("deviceprovider: attribute domain %q contains an invalid character", domain)
		}
	}
	return nil
}

// MapDeviceAttributes maps one Device into a fresh provider-neutral attribute
// map with deterministic qualified keys:
//
//	<domain>/uuid
//	<domain>/pci_address
//	<domain>/model
//	<domain>/device_id
//	<domain>/card_id
//	<domain>/partition_id
//	<domain>/form
//	<domain>/mig_profile
//
// A key is present only when the corresponding Device field is non-empty, or
// when the MIG profile is present in Device.Attributes under "mig_profile".
// Form values are validated against the existing model.Form set, and a present
// MIG profile must parse to a representable memory size. The input map is
// never mutated and every call returns a new map.
//
// This is a provider-neutral helper for offline preparation only. It is NOT
// NVIDIA's actual DRA driver schema, does not register or create ResourceSlices
// or ResourceClaims, and does not claim real NVML, NVIDIA DRA, or CDI support.
func MapDeviceAttributes(device Device, domain string) (map[string]string, error) {
	if err := ValidateAttributeDomain(domain); err != nil {
		return nil, err
	}
	attributes := make(map[string]string, 8)
	add := func(name, value string) error {
		if value == "" {
			return nil
		}
		if err := validateAttributeValue(name, value); err != nil {
			return err
		}
		attributes[domain+"/"+name] = value
		return nil
	}

	if err := add(attributeUUID, device.UUID); err != nil {
		return nil, err
	}
	if err := add(attributePCIAddress, device.PCIAddress); err != nil {
		return nil, err
	}
	if err := add(attributeModel, device.Model); err != nil {
		return nil, err
	}
	if err := add(attributeDeviceID, device.DeviceID); err != nil {
		return nil, err
	}
	if err := add(attributeCardID, device.CardID); err != nil {
		return nil, err
	}
	if err := add(attributePartitionID, device.PartitionID); err != nil {
		return nil, err
	}
	if device.Form != "" {
		switch device.Form {
		case model.FormTimeSlice, model.FormVGPU, model.FormWhole:
		default:
			return nil, fmt.Errorf("deviceprovider: unknown device form %q", device.Form)
		}
		if err := add(attributeForm, string(device.Form)); err != nil {
			return nil, err
		}
	}
	if profile, present := device.Attributes[attributeMIGProfile]; present {
		if _, err := parseMIGProfile(profile); err != nil {
			return nil, fmt.Errorf("deviceprovider: device %q: %w", device.DeviceID, err)
		}
		if err := add(attributeMIGProfile, profile); err != nil {
			return nil, err
		}
	}
	return attributes, nil
}

func validateAttributeValue(name, value string) error {
	if len(value) > maxAttributeValueBytes {
		return fmt.Errorf("deviceprovider: attribute %s value exceeds %d bytes", name, maxAttributeValueBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("deviceprovider: attribute %s value has leading or trailing whitespace", name)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch < 0x20 || ch > 0x7e {
			return fmt.Errorf("deviceprovider: attribute %s value must contain only printable ASCII characters", name)
		}
	}
	return nil
}

func isLowerAlphaNumeric(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9')
}
