package deviceprovider

import (
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

const (
	maxDeviceModelBytes     = 256
	migProfileMemoryUnitMiB = int64(1024)
	migProfileMemoryMaxGiB  = math.MaxInt64 / migProfileMemoryUnitMiB
)

// The listing format is deliberately narrow. Parent GPU lines are unindented;
// MIG instance lines immediately follow their parent with exactly two leading
// spaces. Blank lines and a trailing carriage return are tolerated.
//
// Accepted parent line:
//
//	GPU <index>: <model> (UUID: GPU-<suffix>)
//
// Accepted MIG line:
//
//	MIG <compute>g.<memory>gb Device <index>: (UUID: MIG-<suffix>)
//
// <index> is a canonical non-negative decimal integer (0 or digits without a
// leading zero). The MIG compute and memory counts are positive decimal
// integers without leading zeros. The model must be non-empty printable ASCII
// without surrounding whitespace. UUID suffixes are non-empty printable
// non-space ASCII tokens; model.ValidateCardUUID enforces the shared length
// and character bounds. A MIG line before any parent GPU, a malformed line, a
// duplicate GPU index, MIG device index, or UUID, a profile overflow, or input
// with no GPU lines is rejected.
var (
	gpuListingLine = regexp.MustCompile(`^GPU (0|[1-9][0-9]*): (.+) \(UUID: (GPU-[^()\s]+)\)$`)
	migListingLine = regexp.MustCompile(`^  MIG ([1-9][0-9]*g\.[1-9][0-9]*gb) Device (0|[1-9][0-9]*): \(UUID: (MIG-[^()\s]+)\)$`)
)

type parsedMIG struct {
	index  int
	device Device
}

type parsedGPU struct {
	index        int
	device       Device
	partitions   []parsedMIG
	seenMIGIndex map[int]struct{}
}

// ParseNVIDIASMIListings parses the offline listing format of `nvidia-smi -L`
// described on gpuListingLine and migListingLine. Every parent GPU yields one
// whole-card Device record (FormWhole, MemoryMiB zero because the listing does
// not report total memory). Every MIG line yields one partition Device record
// whose CardID and DeviceID link to its parent, whose PartitionID is the stable
// unique value "mig-<gpu-index>-<mig-index>", and whose MemoryMiB is parsed from
// the profile (for example 1g.5gb becomes 5120 MiB). MIG partitions reuse
// model.FormWhole because model.Form has no MIG value and a MIG instance is an
// indivisible assignable whole within its partition; PartitionID and attributes
// distinguish it from the parent GPU.
//
// Output order is deterministic: GPUs sorted by index, each followed by its
// MIG partitions sorted by MIG device index. This parser is purely offline; it
// does not call NVML, create or destroy MIG instances, or claim real NVIDIA
// DRA/CDI support.
func ParseNVIDIASMIListings(node string, data []byte, observedAtMillis int64) (Snapshot, error) {
	if strings.TrimSpace(node) == "" {
		return Snapshot{}, fmt.Errorf("deviceprovider: node is required")
	}
	if observedAtMillis < 0 {
		return Snapshot{}, fmt.Errorf("deviceprovider: observedAtMillis must be >= 0")
	}

	gpus := make([]*parsedGPU, 0)
	byIndex := make(map[int]*parsedGPU)
	seenUUID := make(map[string]int)
	seenPartition := make(map[string]struct{})
	var current *parsedGPU

	for lineNo, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSuffix(rawLine, "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		if matches := gpuListingLine.FindStringSubmatch(line); matches != nil {
			gpuIndex, err := parseListingIndex("GPU index", matches[1])
			if err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			modelName := matches[2]
			if err := validateListingModel(modelName); err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			uuid := matches[3]
			if err := model.ValidateCardUUID(uuid); err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			if _, duplicate := byIndex[gpuIndex]; duplicate {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: duplicate GPU index %d", lineNo+1, gpuIndex)
			}
			if previousLine, duplicate := seenUUID[uuid]; duplicate {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: duplicate GPU UUID %q (first at line %d)", lineNo+1, uuid, previousLine)
			}
			deviceID := "gpu-" + strconv.Itoa(gpuIndex)
			cardID := node + "/card-" + strconv.Itoa(gpuIndex)
			parent := &parsedGPU{
				index: gpuIndex,
				device: Device{
					PoolID: node, Node: node,
					DeviceID: deviceID, CardID: cardID,
					UUID: uuid, Model: modelName,
					Form: model.FormWhole, MemoryMiB: 0, SliceCount: 1,
					Healthy: true, ReadyAtMillis: observedAtMillis,
					Attributes: map[string]string{
						attributeUUID: uuid, attributeModel: modelName,
					},
				},
				seenMIGIndex: make(map[int]struct{}),
			}
			byIndex[gpuIndex] = parent
			seenUUID[uuid] = lineNo + 1
			gpus = append(gpus, parent)
			current = parent
			continue
		}
		if matches := migListingLine.FindStringSubmatch(line); matches != nil {
			if current == nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: MIG line has no parent GPU", lineNo+1)
			}
			profile := matches[1]
			migIndex, err := parseListingIndex("MIG device index", matches[2])
			if err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			uuid := matches[3]
			if err := model.ValidateCardUUID(uuid); err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			memoryMiB, err := parseMIGProfile(profile)
			if err != nil {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: %w", lineNo+1, err)
			}
			if _, duplicate := current.seenMIGIndex[migIndex]; duplicate {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: duplicate MIG device index %d for GPU %d", lineNo+1, migIndex, current.index)
			}
			if previousLine, duplicate := seenUUID[uuid]; duplicate {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: duplicate UUID %q (first at line %d)", lineNo+1, uuid, previousLine)
			}
			partitionID := fmt.Sprintf("mig-%d-%d", current.index, migIndex)
			if _, duplicate := seenPartition[partitionID]; duplicate {
				return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d: duplicate partition id %q", lineNo+1, partitionID)
			}
			partition := Device{
				PoolID: node, Node: node,
				DeviceID: current.device.DeviceID, CardID: current.device.CardID,
				PartitionID: partitionID,
				UUID:        uuid, Model: current.device.Model,
				Form: model.FormWhole, MemoryMiB: memoryMiB, SliceCount: 1,
				Healthy: true, ReadyAtMillis: observedAtMillis,
				Attributes: map[string]string{
					attributeUUID:           uuid,
					attributeModel:          current.device.Model,
					attributeMIGProfile:     profile,
					attributeMIGDevice:      strconv.Itoa(migIndex),
					attributeParentCardID:   current.device.CardID,
					attributeParentDeviceID: current.device.DeviceID,
					attributeParentUUID:     current.device.UUID,
				},
			}
			current.seenMIGIndex[migIndex] = struct{}{}
			seenUUID[uuid] = lineNo + 1
			seenPartition[partitionID] = struct{}{}
			current.partitions = append(current.partitions, parsedMIG{index: migIndex, device: partition})
			continue
		}
		return Snapshot{}, fmt.Errorf("deviceprovider: listing line %d is not a valid GPU or two-space-indented MIG line", lineNo+1)
	}
	if len(gpus) == 0 {
		return Snapshot{}, fmt.Errorf("deviceprovider: nvidia-smi listing has no GPUs")
	}

	sort.Slice(gpus, func(i, j int) bool { return gpus[i].index < gpus[j].index })
	devices := make([]Device, 0, len(gpus))
	for _, gpu := range gpus {
		devices = append(devices, gpu.device)
		sort.Slice(gpu.partitions, func(i, j int) bool { return gpu.partitions[i].index < gpu.partitions[j].index })
		for _, partition := range gpu.partitions {
			devices = append(devices, partition.device)
		}
	}
	return Snapshot{Devices: devices, ObservedAtMillis: observedAtMillis}, nil
}

func parseListingIndex(kind, value string) (int, error) {
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 0 {
		return 0, fmt.Errorf("%s %q is out of range", kind, value)
	}
	return parsed, nil
}

func validateListingModel(value string) error {
	if value == "" {
		return fmt.Errorf("GPU model is empty")
	}
	if len(value) > maxDeviceModelBytes {
		return fmt.Errorf("GPU model exceeds %d bytes", maxDeviceModelBytes)
	}
	if value != strings.TrimSpace(value) {
		return fmt.Errorf("GPU model has leading or trailing whitespace")
	}
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch < 0x20 || ch > 0x7e {
			return fmt.Errorf("GPU model must contain only printable ASCII characters")
		}
	}
	return nil
}

// parseMIGProfile converts a strict MIG profile token <compute>g.<memory>gb to
// MiB. Only positive canonical decimal integers are accepted. The memory
// multiplication is checked so malformed or extreme profiles cannot wrap.
func parseMIGProfile(profile string) (int64, error) {
	parts := strings.Split(profile, ".")
	if len(parts) != 2 || !strings.HasSuffix(parts[0], "g") || !strings.HasSuffix(parts[1], "gb") {
		return 0, fmt.Errorf("invalid MIG profile %q", profile)
	}
	computeText := strings.TrimSuffix(parts[0], "g")
	memoryText := strings.TrimSuffix(parts[1], "gb")
	if !isCanonicalPositiveDecimal(computeText) || !isCanonicalPositiveDecimal(memoryText) {
		return 0, fmt.Errorf("invalid MIG profile %q", profile)
	}
	compute, err := strconv.ParseInt(computeText, 10, 64)
	if err != nil || compute <= 0 {
		return 0, fmt.Errorf("MIG profile %q compute count is out of range", profile)
	}
	memoryGiB, err := strconv.ParseInt(memoryText, 10, 64)
	if err != nil || memoryGiB <= 0 {
		return 0, fmt.Errorf("MIG profile %q memory is out of range", profile)
	}
	if memoryGiB > migProfileMemoryMaxGiB {
		return 0, fmt.Errorf("MIG profile %q memory overflows MiB", profile)
	}
	return memoryGiB * migProfileMemoryUnitMiB, nil
}

func isCanonicalPositiveDecimal(value string) bool {
	if value == "" || value[0] < '1' || value[0] > '9' {
		return false
	}
	for i := 1; i < len(value); i++ {
		if value[i] < '0' || value[i] > '9' {
			return false
		}
	}
	return true
}
