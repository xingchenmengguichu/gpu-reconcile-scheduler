package deviceprovider

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/strictjson"
)

// This file defines an offline, synthetic provider profile model. A profile
// document maps the nvidia-smi-style model names and MIG profile tokens parsed
// by this package to deterministic provider-neutral attributes and CDI device
// identities. It does not call NVML, create MIG instances, load an NVIDIA
// runtime, or claim real NVIDIA DRA/CDI support. Profiles are required to
// declare provider.synthetic=true so a fixture cannot be mistaken for a real
// provider description.

const (
	profileSchemaVersion = 1
	maxProfileBytes      = 1 << 20
	maxProfileModels     = 256
	maxProfilesPerModel  = 64
	maxProfileSlices     = 1024
	maxProfileMemoryMiB  = math.MaxInt64 / (1024 * 1024)
	maxCDIVersionBytes   = 32
	wholeGPUProfile      = "whole"
)

var (
	// ErrInvalidProfile reports a malformed or inconsistent profile document.
	ErrInvalidProfile = errors.New("deviceprovider: invalid profile")
	// ErrUnknownModel reports a device whose GPU model is not in the profile.
	ErrUnknownModel = errors.New("deviceprovider: unknown GPU model")
	// ErrUnknownProfile reports a MIG profile token not declared for the model.
	ErrUnknownProfile = errors.New("deviceprovider: unknown MIG profile")
	// ErrDuplicateUUID reports a repeated device UUID in one snapshot.
	ErrDuplicateUUID = errors.New("deviceprovider: duplicate device UUID")
	// ErrInvalidGeometry reports inconsistent, invalid, or over-capacity
	// memory/slice geometry for a device, partition, or card.
	ErrInvalidGeometry = errors.New("deviceprovider: invalid geometry")
	// ErrInvalidIdentity reports a missing or conflicting device/partition
	// identity (parent UUID, card ID, device ID, or partition ID).
	ErrInvalidIdentity = errors.New("deviceprovider: invalid device identity")
	// ErrInvalidPartition reports an incomplete or inconsistent MIG partition.
	ErrInvalidPartition = errors.New("deviceprovider: invalid partition identity")
)

// ProviderIdentity names the offline profile author. Synthetic must be true.
type ProviderIdentity struct {
	ID        string `json:"id"`
	Vendor    string `json:"vendor"`
	Name      string `json:"name"`
	Synthetic bool   `json:"synthetic"`
}

// CDIMapping declares the CDI vendor/class pair used to build qualified device
// names for the profile. Kind is "<vendor>/<class>" and a qualified device is
// "<vendor>/<class>=<deviceName>".
type CDIMapping struct {
	Vendor  string `json:"vendor"`
	Class   string `json:"class"`
	Version string `json:"version"`
}

// MIGProfile describes one MIG profile geometry. Profile is the token shape
// used by nvidia-smi listings (<compute>g.<memory>gb); ComputeSlices and
// MemoryMiB must match that token, and SliceCount is the partition's assignable
// slice capacity.
type MIGProfile struct {
	Profile       string `json:"profile"`
	ComputeSlices int    `json:"compute_slices"`
	MemoryMiB     int64  `json:"memory_mib"`
	SliceCount    int    `json:"slice_count"`
}

// GPUModel describes one whole-GPU model and its supported MIG profiles.
// MIGSlices is the model's total number of MIG compute slices (for example 7
// on an A100 40GB profile) and bounds partition geometry and capacity.
type GPUModel struct {
	Model       string       `json:"model"`
	Vendor      string       `json:"vendor"`
	MemoryMiB   int64        `json:"memory_mib"`
	MIGSlices   int          `json:"mig_slices"`
	MIGProfiles []MIGProfile `json:"mig_profiles,omitempty"`
}

// ProfileDocument is the strict JSON shape of an offline provider profile:
//
//	{"schema_version":1,
//	 "provider":{"id":"...","vendor":"nvidia","name":"...","synthetic":true},
//	 "attribute_domain":"gpu-reconcile.io",
//	 "cdi":{"vendor":"dra.gpu-reconcile.io","class":"gpu","version":"0.6.0"},
//	 "models":[{"model":"NVIDIA A100-SXM4-40GB","vendor":"nvidia",
//	   "memory_mib":40960,"mig_slices":7,
//	   "mig_profiles":[{"profile":"1g.5gb","compute_slices":1,
//	     "memory_mib":5120,"slice_count":1}]}]}
type ProfileDocument struct {
	SchemaVersion   int              `json:"schema_version"`
	Provider        ProviderIdentity `json:"provider"`
	AttributeDomain string           `json:"attribute_domain"`
	CDI             CDIMapping       `json:"cdi"`
	Models          []GPUModel       `json:"models"`
}

// ProfileSet is a validated, immutable offline provider profile.
type ProfileSet struct {
	document ProfileDocument
	models   map[string]GPUModel
	profiles map[string]map[string]MIGProfile
}

// CDIIdentity is the deterministic CDI identity of one resolved device.
type CDIIdentity struct {
	Vendor        string
	Class         string
	Kind          string
	DeviceName    string
	QualifiedName string
}

// ResolvedDevice is the deterministic profile mapping of one Device. Profile
// is "whole" for a whole GPU or the MIG profile token for a partition.
// CardUUID is the physical card UUID (the device UUID for a whole GPU and the
// parent GPU UUID for a MIG partition). Attributes are fresh qualified
// attributes under the profile's attribute domain, combining
// MapDeviceAttributes with profile/geometry fields.
type ResolvedDevice struct {
	PoolID        string
	Node          string
	DeviceID      string
	CardID        string
	PartitionID   string
	UUID          string
	CardUUID      string
	PCIAddress    string
	Model         string
	Profile       string
	Form          model.Form
	MemoryMiB     int64
	SliceCount    int
	ComputeSlices int
	Attributes    map[string]string
	CDI           CDIIdentity
}

// ParseProfiles strictly decodes and validates one offline profile document.
// Unknown fields, duplicate fields, trailing data, and validation failures are
// rejected fail-closed.
func ParseProfiles(data []byte) (*ProfileSet, error) {
	if len(data) > maxProfileBytes {
		return nil, fmt.Errorf("%w: document exceeds %d bytes", ErrInvalidProfile, maxProfileBytes)
	}
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: document is empty", ErrInvalidProfile)
	}
	if trimmed[0] != '{' {
		return nil, fmt.Errorf("%w: document must be one JSON object", ErrInvalidProfile)
	}
	var document ProfileDocument
	if err := strictjson.Decode(trimmed, &document); err != nil {
		return nil, fmt.Errorf("deviceprovider: parse profile: %w", err)
	}
	return newProfileSet(document)
}

func newProfileSet(document ProfileDocument) (*ProfileSet, error) {
	if document.SchemaVersion != profileSchemaVersion {
		return nil, fmt.Errorf("%w: schema_version must be %d", ErrInvalidProfile, profileSchemaVersion)
	}
	if err := validateProfileText("provider.id", document.Provider.ID, 128); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if err := validateLowerToken("provider.vendor", document.Provider.Vendor, 63); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if err := validateProfileText("provider.name", document.Provider.Name, 256); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if !document.Provider.Synthetic {
		return nil, fmt.Errorf("%w: provider.synthetic must be true; this package only accepts offline synthetic profiles", ErrInvalidProfile)
	}
	if err := ValidateAttributeDomain(document.AttributeDomain); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if err := ValidateAttributeDomain(document.CDI.Vendor); err != nil {
		return nil, fmt.Errorf("%w: cdi.vendor: %v", ErrInvalidProfile, err)
	}
	if err := validateLowerToken("cdi.class", document.CDI.Class, 63); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if err := validateCDIVersion(document.CDI.Version); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidProfile, err)
	}
	if len(document.Models) == 0 {
		return nil, fmt.Errorf("%w: models is required", ErrInvalidProfile)
	}
	if len(document.Models) > maxProfileModels {
		return nil, fmt.Errorf("%w: models exceeds %d entries", ErrInvalidProfile, maxProfileModels)
	}

	set := &ProfileSet{
		models:   make(map[string]GPUModel, len(document.Models)),
		profiles: make(map[string]map[string]MIGProfile, len(document.Models)),
	}
	models := make([]GPUModel, 0, len(document.Models))
	for _, modelProfile := range document.Models {
		if err := validateListingModel(modelProfile.Model); err != nil {
			return nil, fmt.Errorf("%w: model name: %v", ErrInvalidProfile, err)
		}
		if _, duplicate := set.models[modelProfile.Model]; duplicate {
			return nil, fmt.Errorf("%w: duplicate model %q", ErrInvalidProfile, modelProfile.Model)
		}
		if modelProfile.Vendor != document.Provider.Vendor {
			return nil, fmt.Errorf("%w: model %q vendor %q does not match provider vendor %q", ErrInvalidProfile, modelProfile.Model, modelProfile.Vendor, document.Provider.Vendor)
		}
		if modelProfile.MemoryMiB <= 0 || modelProfile.MemoryMiB > maxProfileMemoryMiB {
			return nil, fmt.Errorf("%w: model %q memory_mib %d is out of range", ErrInvalidProfile, modelProfile.Model, modelProfile.MemoryMiB)
		}
		if modelProfile.MIGSlices <= 0 || modelProfile.MIGSlices > maxProfileSlices {
			return nil, fmt.Errorf("%w: model %q mig_slices %d is out of range", ErrInvalidProfile, modelProfile.Model, modelProfile.MIGSlices)
		}
		if len(modelProfile.MIGProfiles) > maxProfilesPerModel {
			return nil, fmt.Errorf("%w: model %q has more than %d MIG profiles", ErrInvalidProfile, modelProfile.Model, maxProfilesPerModel)
		}
		profiles := make(map[string]MIGProfile, len(modelProfile.MIGProfiles))
		clonedProfiles := make([]MIGProfile, 0, len(modelProfile.MIGProfiles))
		for _, profile := range modelProfile.MIGProfiles {
			if _, duplicate := profiles[profile.Profile]; duplicate {
				return nil, fmt.Errorf("%w: model %q has duplicate MIG profile %q", ErrInvalidProfile, modelProfile.Model, profile.Profile)
			}
			computeSlices, memoryMiB, err := parseMIGProfileGeometry(profile.Profile)
			if err != nil {
				return nil, fmt.Errorf("%w: model %q: %v", ErrInvalidProfile, modelProfile.Model, err)
			}
			if profile.ComputeSlices != computeSlices || profile.MemoryMiB != memoryMiB {
				return nil, fmt.Errorf("%w: model %q profile %q geometry compute_slices=%d memory_mib=%d does not match token geometry compute_slices=%d memory_mib=%d",
					ErrInvalidProfile, modelProfile.Model, profile.Profile, profile.ComputeSlices, profile.MemoryMiB, computeSlices, memoryMiB)
			}
			if profile.SliceCount <= 0 || profile.SliceCount > modelProfile.MIGSlices {
				return nil, fmt.Errorf("%w: model %q profile %q slice_count %d is out of range 1..%d",
					ErrInvalidProfile, modelProfile.Model, profile.Profile, profile.SliceCount, modelProfile.MIGSlices)
			}
			if computeSlices > modelProfile.MIGSlices {
				return nil, fmt.Errorf("%w: model %q profile %q compute_slices %d exceeds mig_slices %d",
					ErrInvalidProfile, modelProfile.Model, profile.Profile, computeSlices, modelProfile.MIGSlices)
			}
			if memoryMiB > modelProfile.MemoryMiB {
				return nil, fmt.Errorf("%w: model %q profile %q memory_mib %d exceeds model memory_mib %d",
					ErrInvalidProfile, modelProfile.Model, profile.Profile, memoryMiB, modelProfile.MemoryMiB)
			}
			profiles[profile.Profile] = profile
			clonedProfiles = append(clonedProfiles, profile)
		}
		cloned := modelProfile
		cloned.MIGProfiles = clonedProfiles
		set.models[cloned.Model] = cloned
		set.profiles[cloned.Model] = profiles
		models = append(models, cloned)
	}
	set.document = ProfileDocument{
		SchemaVersion:   document.SchemaVersion,
		Provider:        document.Provider,
		AttributeDomain: document.AttributeDomain,
		CDI:             document.CDI,
		Models:          models,
	}
	return set, nil
}

// Provider returns the profile provider identity.
func (s *ProfileSet) Provider() ProviderIdentity {
	if s == nil {
		return ProviderIdentity{}
	}
	return s.document.Provider
}

// AttributeDomain returns the profile's qualified attribute domain.
func (s *ProfileSet) AttributeDomain() string {
	if s == nil {
		return ""
	}
	return s.document.AttributeDomain
}

// CDI returns the profile's CDI vendor/class mapping.
func (s *ProfileSet) CDI() CDIMapping {
	if s == nil {
		return CDIMapping{}
	}
	return s.document.CDI
}

// Models returns copies of the declared GPU models in document order.
func (s *ProfileSet) Models() []GPUModel {
	if s == nil {
		return nil
	}
	models := make([]GPUModel, 0, len(s.document.Models))
	for _, modelProfile := range s.document.Models {
		cloned := modelProfile
		cloned.MIGProfiles = append([]MIGProfile(nil), modelProfile.MIGProfiles...)
		models = append(models, cloned)
	}
	return models
}

// Model returns a copy of one declared GPU model.
func (s *ProfileSet) Model(name string) (GPUModel, bool) {
	if s == nil {
		return GPUModel{}, false
	}
	modelProfile, ok := s.models[name]
	if !ok {
		return GPUModel{}, false
	}
	modelProfile.MIGProfiles = append([]MIGProfile(nil), modelProfile.MIGProfiles...)
	return modelProfile, true
}

// MIGProfile returns one declared MIG profile for a model.
func (s *ProfileSet) MIGProfile(modelName, profile string) (MIGProfile, bool) {
	if s == nil {
		return MIGProfile{}, false
	}
	profiles, ok := s.profiles[modelName]
	if !ok {
		return MIGProfile{}, false
	}
	migProfile, ok := profiles[profile]
	return migProfile, ok
}

// CDIIdentity builds the deterministic CDI identity for one device name under
// the profile's vendor/class mapping.
func (s *ProfileSet) CDIIdentity(deviceName string) (CDIIdentity, error) {
	if s == nil {
		return CDIIdentity{}, fmt.Errorf("deviceprovider: profile set is nil")
	}
	if err := validateCDIDeviceName(deviceName); err != nil {
		return CDIIdentity{}, err
	}
	kind := s.document.CDI.Vendor + "/" + s.document.CDI.Class
	return CDIIdentity{
		Vendor:        s.document.CDI.Vendor,
		Class:         s.document.CDI.Class,
		Kind:          kind,
		DeviceName:    deviceName,
		QualifiedName: kind + "=" + deviceName,
	}, nil
}

// ResolveDevice deterministically maps one device from a parsed nvidia-smi/MIG
// snapshot to its profile, partition identity, qualified attributes, and CDI
// identity. Unknown models/profiles, invalid geometry, and missing or
// conflicting partition identity fail closed. A MIG partition must carry its
// parent_uuid attribute when resolved outside a snapshot.
func (s *ProfileSet) ResolveDevice(device Device) (ResolvedDevice, error) {
	if s == nil {
		return ResolvedDevice{}, fmt.Errorf("deviceprovider: profile set is nil")
	}
	return s.resolveDevice(device, nil)
}

// ResolveSnapshot deterministically maps every device of a snapshot. The
// result is sorted by node, card ID, device ID, partition ID, and UUID.
// Duplicate UUIDs, unknown models/profiles, invalid or over-capacity geometry
// (per device or aggregated per card), multiple whole-GPU records for one
// card, and duplicate partition IDs fail closed. A parsed nvidia-smi listing
// legitimately contains both a parent whole-GPU record and its MIG partitions
// on the same card; the whole record is the card parent and does not consume
// partition capacity.
func (s *ProfileSet) ResolveSnapshot(snapshot Snapshot) ([]ResolvedDevice, error) {
	if s == nil {
		return nil, fmt.Errorf("deviceprovider: profile set is nil")
	}
	if len(snapshot.Devices) == 0 {
		return nil, fmt.Errorf("deviceprovider: snapshot has no devices")
	}
	if snapshot.ObservedAtMillis < 0 {
		return nil, fmt.Errorf("deviceprovider: observedAtMillis must be >= 0")
	}

	seenUUID := make(map[string]string, len(snapshot.Devices))
	for _, device := range snapshot.Devices {
		if device.UUID == "" {
			continue
		}
		if previous, duplicate := seenUUID[device.UUID]; duplicate {
			return nil, fmt.Errorf("%w: %q (devices %q and %q)", ErrDuplicateUUID, device.UUID, previous, device.DeviceID)
		}
		seenUUID[device.UUID] = device.DeviceID
	}

	parents := make(map[string]string)
	wholeCards := make(map[string]struct{})
	for _, device := range snapshot.Devices {
		_, hasMIGKey := device.Attributes[attributeMIGProfile]
		if device.PartitionID != "" || hasMIGKey {
			continue
		}
		if device.Node == "" || device.CardID == "" || device.UUID == "" {
			continue
		}
		key := device.Node + "\x00" + device.CardID
		if _, duplicate := wholeCards[key]; duplicate {
			return nil, fmt.Errorf("%w: duplicate whole-GPU device for card %q on node %q", ErrInvalidGeometry, device.CardID, device.Node)
		}
		wholeCards[key] = struct{}{}
		parents[key] = device.UUID
	}

	type cardState struct {
		modelName     string
		hasWhole      bool
		partitionIDs  map[string]struct{}
		computeSlices int
		memoryMiB     int64
		sliceCount    int
	}
	cards := make(map[string]*cardState)
	seenIdentity := make(map[string]struct{}, len(snapshot.Devices))
	resolved := make([]ResolvedDevice, 0, len(snapshot.Devices))
	for _, device := range snapshot.Devices {
		resolvedDevice, err := s.resolveDevice(device, parents)
		if err != nil {
			return nil, err
		}
		identityKey := strings.Join([]string{
			resolvedDevice.Node, resolvedDevice.CardID, resolvedDevice.DeviceID, resolvedDevice.PartitionID,
		}, "\x00")
		if _, duplicate := seenIdentity[identityKey]; duplicate {
			return nil, fmt.Errorf("%w: duplicate device identity %s/%s/%s/%s",
				ErrInvalidIdentity, resolvedDevice.Node, resolvedDevice.CardID, resolvedDevice.DeviceID, resolvedDevice.PartitionID)
		}
		seenIdentity[identityKey] = struct{}{}

		cardKey := resolvedDevice.Node + "\x00" + resolvedDevice.CardID
		state := cards[cardKey]
		if state == nil {
			state = &cardState{modelName: resolvedDevice.Model, partitionIDs: make(map[string]struct{})}
			cards[cardKey] = state
		}
		if state.modelName != resolvedDevice.Model {
			return nil, fmt.Errorf("%w: card %q mixes models %q and %q", ErrInvalidGeometry, resolvedDevice.CardID, state.modelName, resolvedDevice.Model)
		}
		gpuModel := s.models[resolvedDevice.Model]
		if resolvedDevice.PartitionID == "" {
			// The parent whole-GPU record and its MIG partitions share a card;
			// only one whole-GPU record per card is allowed.
			if state.hasWhole {
				return nil, fmt.Errorf("%w: card %q has multiple whole-GPU devices", ErrInvalidGeometry, resolvedDevice.CardID)
			}
			state.hasWhole = true
		} else {
			if _, duplicate := state.partitionIDs[resolvedDevice.PartitionID]; duplicate {
				return nil, fmt.Errorf("%w: card %q has duplicate partition_id %q", ErrInvalidGeometry, resolvedDevice.CardID, resolvedDevice.PartitionID)
			}
			state.partitionIDs[resolvedDevice.PartitionID] = struct{}{}
			state.computeSlices += resolvedDevice.ComputeSlices
			state.memoryMiB += resolvedDevice.MemoryMiB
			state.sliceCount += resolvedDevice.SliceCount
			if state.computeSlices > gpuModel.MIGSlices {
				return nil, fmt.Errorf("%w: card %q partitions use %d compute slices, exceeding model %q capacity %d",
					ErrInvalidGeometry, resolvedDevice.CardID, state.computeSlices, gpuModel.Model, gpuModel.MIGSlices)
			}
			if state.memoryMiB > gpuModel.MemoryMiB {
				return nil, fmt.Errorf("%w: card %q partitions use %d MiB, exceeding model %q capacity %d MiB",
					ErrInvalidGeometry, resolvedDevice.CardID, state.memoryMiB, gpuModel.Model, gpuModel.MemoryMiB)
			}
			if state.sliceCount > gpuModel.MIGSlices {
				return nil, fmt.Errorf("%w: card %q partitions use %d assignable slices, exceeding model %q capacity %d",
					ErrInvalidGeometry, resolvedDevice.CardID, state.sliceCount, gpuModel.Model, gpuModel.MIGSlices)
			}
		}
		resolved = append(resolved, resolvedDevice)
	}
	sort.SliceStable(resolved, func(i, j int) bool {
		left, right := resolved[i], resolved[j]
		if left.Node != right.Node {
			return left.Node < right.Node
		}
		if left.CardID != right.CardID {
			return left.CardID < right.CardID
		}
		if left.DeviceID != right.DeviceID {
			return left.DeviceID < right.DeviceID
		}
		if left.PartitionID != right.PartitionID {
			return left.PartitionID < right.PartitionID
		}
		return left.UUID < right.UUID
	})
	return resolved, nil
}

func (s *ProfileSet) resolveDevice(device Device, parents map[string]string) (ResolvedDevice, error) {
	if strings.TrimSpace(device.Node) == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device node is required", ErrInvalidIdentity)
	}
	if device.PoolID == "" {
		device.PoolID = device.Node
	}
	if strings.TrimSpace(device.DeviceID) == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device ID is required", ErrInvalidIdentity)
	}
	if strings.TrimSpace(device.CardID) == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q card ID is required", ErrInvalidIdentity, device.DeviceID)
	}
	if device.UUID == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q UUID is required", ErrInvalidIdentity, device.DeviceID)
	}
	if err := model.ValidateCardUUID(device.UUID); err != nil {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q: %v", ErrInvalidIdentity, device.DeviceID, err)
	}
	if err := model.ValidateCardPCIAddress(device.PCIAddress); err != nil {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q: %v", ErrInvalidIdentity, device.DeviceID, err)
	}

	gpuModel, ok := s.models[device.Model]
	if !ok {
		return ResolvedDevice{}, fmt.Errorf("%w: %q", ErrUnknownModel, device.Model)
	}

	migToken, hasMIGKey := device.Attributes[attributeMIGProfile]
	if hasMIGKey && migToken == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q has an empty mig_profile", ErrInvalidPartition, device.DeviceID)
	}
	isPartition := device.PartitionID != "" || hasMIGKey
	if isPartition && device.PartitionID == "" {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q has mig_profile %q without partition_id", ErrInvalidPartition, device.DeviceID, migToken)
	}
	if isPartition && !hasMIGKey {
		return ResolvedDevice{}, fmt.Errorf("%w: device %q partition %q has no mig_profile", ErrInvalidPartition, device.DeviceID, device.PartitionID)
	}

	var (
		form          = device.Form
		profileName   string
		memoryMiB     int64
		sliceCount    int
		computeSlices int
		cardUUID      string
		deviceName    string
	)
	if form == "" {
		form = model.FormWhole
	}
	if !isPartition {
		profileName = wholeGPUProfile
		memoryMiB = device.MemoryMiB
		if memoryMiB == 0 {
			memoryMiB = gpuModel.MemoryMiB
		}
		if memoryMiB <= 0 || memoryMiB > gpuModel.MemoryMiB {
			return ResolvedDevice{}, fmt.Errorf("%w: whole GPU %q memory %d MiB is invalid for model %q capacity %d MiB",
				ErrInvalidGeometry, device.DeviceID, memoryMiB, gpuModel.Model, gpuModel.MemoryMiB)
		}
		sliceCount = device.SliceCount
		if sliceCount == 0 {
			sliceCount = 1
		}
		if sliceCount < 0 || sliceCount > gpuModel.MIGSlices {
			return ResolvedDevice{}, fmt.Errorf("%w: whole GPU %q slice_count %d exceeds model %q capacity %d",
				ErrInvalidGeometry, device.DeviceID, sliceCount, gpuModel.Model, gpuModel.MIGSlices)
		}
		cardUUID = device.UUID
		deviceName = device.DeviceID
	} else {
		if err := validateAttributeValue(attributePartitionID, device.PartitionID); err != nil {
			return ResolvedDevice{}, fmt.Errorf("%w: %v", ErrInvalidPartition, err)
		}
		profile, ok := s.profiles[device.Model][migToken]
		if !ok {
			return ResolvedDevice{}, fmt.Errorf("%w: %q for model %q", ErrUnknownProfile, migToken, device.Model)
		}
		if device.MemoryMiB < 0 || (device.MemoryMiB != 0 && device.MemoryMiB != profile.MemoryMiB) {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG device %q memory %d MiB does not match profile %q memory %d MiB",
				ErrInvalidGeometry, device.DeviceID, device.MemoryMiB, profile.Profile, profile.MemoryMiB)
		}
		if device.SliceCount < 0 || (device.SliceCount != 0 && device.SliceCount != profile.SliceCount) {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG device %q slice_count %d does not match profile %q slice_count %d",
				ErrInvalidGeometry, device.DeviceID, device.SliceCount, profile.Profile, profile.SliceCount)
		}
		profileName = profile.Profile
		memoryMiB = profile.MemoryMiB
		sliceCount = profile.SliceCount
		computeSlices = profile.ComputeSlices
		deviceName = device.DeviceID + "-" + device.PartitionID

		parentUUID := device.Attributes[attributeParentUUID]
		if parentUUID == "" && parents != nil {
			parentUUID = parents[device.Node+"\x00"+device.CardID]
		}
		if parentUUID == "" {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q is missing parent UUID", ErrInvalidPartition, deviceName)
		}
		if err := model.ValidateCardUUID(parentUUID); err != nil {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q parent UUID: %v", ErrInvalidPartition, deviceName, err)
		}
		if parentUUID == device.UUID {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q parent UUID equals device UUID", ErrInvalidPartition, deviceName)
		}
		if parentCard, ok := device.Attributes[attributeParentCardID]; ok && parentCard != "" && parentCard != device.CardID {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q parent_card_id %q does not match card_id %q",
				ErrInvalidPartition, deviceName, parentCard, device.CardID)
		}
		if parentDevice, ok := device.Attributes[attributeParentDeviceID]; ok && parentDevice != "" && parentDevice != device.DeviceID {
			return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q parent_device_id %q does not match device_id %q",
				ErrInvalidPartition, deviceName, parentDevice, device.DeviceID)
		}
		if parents != nil {
			if parent, ok := parents[device.Node+"\x00"+device.CardID]; ok && parent != "" && parent != parentUUID {
				return ResolvedDevice{}, fmt.Errorf("%w: MIG partition %q parent UUID %q does not match parent GPU UUID %q",
					ErrInvalidPartition, deviceName, parentUUID, parent)
			}
		}
		cardUUID = parentUUID
	}

	mappedDevice := device
	mappedDevice.Form = form
	attributes, err := MapDeviceAttributes(mappedDevice, s.document.AttributeDomain)
	if err != nil {
		return ResolvedDevice{}, err
	}
	addAttribute := func(name, value string) error {
		if err := validateAttributeValue(name, value); err != nil {
			return err
		}
		attributes[s.document.AttributeDomain+"/"+name] = value
		return nil
	}
	if err := addAttribute("profile", profileName); err != nil {
		return ResolvedDevice{}, err
	}
	if err := addAttribute("memory_mib", strconv.FormatInt(memoryMiB, 10)); err != nil {
		return ResolvedDevice{}, err
	}
	if err := addAttribute("slice_count", strconv.Itoa(sliceCount)); err != nil {
		return ResolvedDevice{}, err
	}
	if isPartition {
		if err := addAttribute("compute_slices", strconv.Itoa(computeSlices)); err != nil {
			return ResolvedDevice{}, err
		}
		if err := addAttribute("parent_uuid", cardUUID); err != nil {
			return ResolvedDevice{}, err
		}
		if migDevice, ok := device.Attributes[attributeMIGDevice]; ok && migDevice != "" {
			if err := addAttribute("mig_device", migDevice); err != nil {
				return ResolvedDevice{}, err
			}
		}
	}
	cdiIdentity, err := s.CDIIdentity(deviceName)
	if err != nil {
		return ResolvedDevice{}, err
	}
	return ResolvedDevice{
		PoolID:        device.PoolID,
		Node:          device.Node,
		DeviceID:      device.DeviceID,
		CardID:        device.CardID,
		PartitionID:   device.PartitionID,
		UUID:          device.UUID,
		CardUUID:      cardUUID,
		PCIAddress:    device.PCIAddress,
		Model:         device.Model,
		Profile:       profileName,
		Form:          form,
		MemoryMiB:     memoryMiB,
		SliceCount:    sliceCount,
		ComputeSlices: computeSlices,
		Attributes:    attributes,
		CDI:           cdiIdentity,
	}, nil
}

func parseMIGProfileGeometry(profile string) (int, int64, error) {
	memoryMiB, err := parseMIGProfile(profile)
	if err != nil {
		return 0, 0, err
	}
	dot := strings.IndexByte(profile, '.')
	if dot <= 1 {
		return 0, 0, fmt.Errorf("invalid MIG profile %q", profile)
	}
	compute, err := strconv.Atoi(profile[:dot-1])
	if err != nil || compute <= 0 {
		return 0, 0, fmt.Errorf("MIG profile %q compute count is out of range", profile)
	}
	return compute, memoryMiB, nil
}

func validateProfileText(kind, value string, maxBytes int) error {
	if value == "" {
		return fmt.Errorf("%s is required", kind)
	}
	if len(value) > maxBytes {
		return fmt.Errorf("%s exceeds %d bytes", kind, maxBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("%s has leading or trailing whitespace", kind)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch < 0x20 || ch > 0x7e {
			return fmt.Errorf("%s must contain only printable ASCII characters", kind)
		}
	}
	return nil
}

func validateLowerToken(kind, value string, maxBytes int) error {
	if err := validateProfileText(kind, value, maxBytes); err != nil {
		return err
	}
	if !isLowerAlphaNumeric(value[0]) || !isLowerAlphaNumeric(value[len(value)-1]) {
		return fmt.Errorf("%s %q must start and end with a lowercase letter or digit", kind, value)
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if isLowerAlphaNumeric(ch) || ch == '-' {
			continue
		}
		return fmt.Errorf("%s %q contains an invalid character", kind, value)
	}
	return nil
}

func validateCDIVersion(value string) error {
	if err := validateProfileText("cdi.version", value, maxCDIVersionBytes); err != nil {
		return err
	}
	parts := strings.Split(value, ".")
	if len(parts) != 3 {
		return fmt.Errorf("cdi.version %q must be MAJOR.MINOR.PATCH", value)
	}
	for _, part := range parts {
		if part == "" {
			return fmt.Errorf("cdi.version %q must be MAJOR.MINOR.PATCH", value)
		}
		for i := 0; i < len(part); i++ {
			if part[i] < '0' || part[i] > '9' {
				return fmt.Errorf("cdi.version %q must be numeric MAJOR.MINOR.PATCH", value)
			}
		}
	}
	return nil
}

func validateCDIDeviceName(name string) error {
	if name == "" {
		return fmt.Errorf("deviceprovider: CDI device name is required")
	}
	if len(name) > maxAttributeDomainBytes {
		return fmt.Errorf("deviceprovider: CDI device name exceeds %d bytes", maxAttributeDomainBytes)
	}
	if name != strings.TrimSpace(name) {
		return fmt.Errorf("deviceprovider: CDI device name has leading or trailing whitespace")
	}
	if name == "." || name == ".." {
		return fmt.Errorf("deviceprovider: CDI device name %q is not allowed", name)
	}
	for i := 0; i < len(name); i++ {
		ch := name[i]
		if ch <= 0x20 || ch >= 0x7f {
			return fmt.Errorf("deviceprovider: CDI device name must contain only printable non-space ASCII characters")
		}
		if ch == '/' || ch == '=' {
			return fmt.Errorf("deviceprovider: CDI device name must not contain '/' or '='")
		}
	}
	return nil
}
