// Command provider-profile-cdi runs the pre-registered offline provider
// profile and CDI identity walk. It maps a synthetic nvidia-smi/MIG fixture
// inventory through an offline provider profile to card/partition attributes,
// ResourceSlice-style selector attributes, exact claim selector matching, and
// CDI device identity, with fail-closed negative controls.
//
// The fixtures and profile are synthetic and offline. This experiment does not
// call NVML, load an NVIDIA runtime, run a real CDI runtime, or claim NVIDIA
// driver validation.
package main

import (
	"bytes"
	_ "embed"
	"encoding/csv"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/deviceprovider"
)

//go:embed testdata/provider-profile.json
var profileFixture []byte

//go:embed testdata/nvidia-smi-listing.txt
var inventoryFixture []byte

const (
	fixtureNode         = "node-a"
	fixtureObservedAt   = int64(5000)
	expectedDomain      = "gpu-reconcile.io"
	expectedCDIKind     = "dra.gpu-reconcile.io/gpu"
	positiveCaseKind    = "positive"
	negativeCaseKind    = "negative"
	generationChangeGen = int64(2)
	claimGeneration     = int64(1)
)

var (
	expectedPositiveCases = []string{"gpu-0", "gpu-0-mig-0-0", "gpu-0-mig-0-1", "gpu-1", "gpu-1-mig-1-0"}
	expectedNegativeCases = []string{"duplicate_uuid", "unknown_profile", "over_capacity_geometry", "generation_change", "wrong_selector"}

	positiveExpectations = map[string]struct {
		profile   string
		memoryMiB int64
		slices    int
		compute   int
		qualified string
	}{
		"gpu-0":         {profile: "whole", memoryMiB: 40960, slices: 1, compute: 0, qualified: "dra.gpu-reconcile.io/gpu=gpu-0"},
		"gpu-0-mig-0-0": {profile: "1g.5gb", memoryMiB: 5120, slices: 1, compute: 1, qualified: "dra.gpu-reconcile.io/gpu=gpu-0-mig-0-0"},
		"gpu-0-mig-0-1": {profile: "2g.10gb", memoryMiB: 10240, slices: 1, compute: 2, qualified: "dra.gpu-reconcile.io/gpu=gpu-0-mig-0-1"},
		"gpu-1":         {profile: "whole", memoryMiB: 40960, slices: 1, compute: 0, qualified: "dra.gpu-reconcile.io/gpu=gpu-1"},
		"gpu-1-mig-1-0": {profile: "1g.5gb", memoryMiB: 5120, slices: 1, compute: 1, qualified: "dra.gpu-reconcile.io/gpu=gpu-1-mig-1-0"},
	}
)

type row struct {
	CaseID             string
	CaseKind           string
	Stage              string
	DeviceName         string
	DeviceID           string
	CardID             string
	PartitionID        string
	UUID               string
	CardUUID           string
	Model              string
	Profile            string
	MemoryMiB          int64
	SliceCount         int
	ComputeSlices      int
	AttributeDomain    string
	ProviderAttributes string
	SliceAttributes    string
	ClaimSelector      string
	ClaimGeneration    int64
	SliceGeneration    int64
	SelectorMatch      bool
	CDIKind            string
	CDIDeviceName      string
	CDIQualifiedName   string
	Rejected           bool
	ErrorStage         string
	ErrorKind          string
	OracleViolation    int
	Verdict            string
}

var csvHeader = []string{
	"case_id", "case_kind", "stage", "device_name", "device_id", "card_id", "partition_id",
	"uuid", "card_uuid", "model", "profile", "memory_mib", "slice_count", "compute_slices",
	"attribute_domain", "provider_attributes", "slice_attributes", "claim_selector",
	"claim_generation", "slice_generation", "selector_match",
	"cdi_kind", "cdi_device_name", "cdi_qualified_name",
	"rejected", "error_stage", "error_kind", "oracle_violation", "verdict",
}

func main() {
	outPath := flag.String("out", "experiments/provider-profile-cdi/data/provider-profile-cdi.csv", "CSV output path")
	flag.Parse()

	rows, err := runExperiment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "provider-profile-cdi: %v\n", err)
		os.Exit(1)
	}
	if err := validateCriteria(rows); err != nil {
		fmt.Fprintf(os.Stderr, "provider-profile-cdi: criteria: %v\n", err)
		os.Exit(1)
	}
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintf(os.Stderr, "provider-profile-cdi: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runExperiment() ([]row, error) {
	profiles, err := deviceprovider.ParseProfiles(profileFixture)
	if err != nil {
		return nil, fmt.Errorf("parse profile fixture: %w", err)
	}
	snapshot, err := deviceprovider.ParseNVIDIASMIListings(fixtureNode, inventoryFixture, fixtureObservedAt)
	if err != nil {
		return nil, fmt.Errorf("parse inventory fixture: %w", err)
	}
	resolved, err := profiles.ResolveSnapshot(snapshot)
	if err != nil {
		return nil, fmt.Errorf("resolve inventory: %w", err)
	}
	domain := profiles.AttributeDomain()
	if domain != expectedDomain {
		return nil, fmt.Errorf("profile attribute domain %q, want %q", domain, expectedDomain)
	}

	rows := make([]row, 0, len(resolved)+len(expectedNegativeCases))
	for _, device := range resolved {
		rows = append(rows, positiveRow(device, domain))
	}

	duplicateRow, err := duplicateUUIDRow(profiles, snapshot, domain)
	if err != nil {
		return nil, err
	}
	rows = append(rows, duplicateRow)

	unknownRow, err := unknownProfileRow(profiles, snapshot, domain)
	if err != nil {
		return nil, err
	}
	rows = append(rows, unknownRow)

	overCapacityRow, err := overCapacityGeometryRow(profiles, snapshot, domain)
	if err != nil {
		return nil, err
	}
	rows = append(rows, overCapacityRow)

	selectorDevice, ok := findResolved(resolved, "gpu-0-mig-0-0")
	if !ok {
		return nil, fmt.Errorf("fixture resolution is missing gpu-0-mig-0-0")
	}
	generationAttrs := sliceAttributes(selectorDevice, domain)
	generationSelector := exactClaimSelector(selectorDevice, domain)
	rows = append(rows, selectorNegativeRow(
		"generation_change", selectorDevice, domain, generationAttrs, generationSelector,
		claimGeneration, generationChangeGen, "generation_mismatch",
	))
	wrongSelector := cloneStringMap(exactClaimSelector(selectorDevice, domain))
	wrongSelector[domain+"/partition_id"] = "mig-0-9"
	rows = append(rows, selectorNegativeRow(
		"wrong_selector", selectorDevice, domain, sliceAttributes(selectorDevice, domain), wrongSelector,
		claimGeneration, claimGeneration, "selector_mismatch",
	))
	return rows, nil
}

func positiveRow(device deviceprovider.ResolvedDevice, domain string) row {
	r := rowFromResolved(device.CDI.DeviceName, device, domain)
	sliceAttrs := sliceAttributes(device, domain)
	selector := exactClaimSelector(device, domain)
	r.SelectorMatch = matchesClaim(sliceAttrs, selector, claimGeneration, claimGeneration)
	r.Rejected = !r.SelectorMatch
	if r.Rejected {
		r.Stage = "selector"
		r.ErrorStage = "selector"
		r.ErrorKind = "selector_mismatch"
	}
	r.OracleViolation = oracleViolation(r)
	r.Verdict = verdict(r.OracleViolation)
	return r
}

func rowFromResolved(caseID string, device deviceprovider.ResolvedDevice, domain string) row {
	return row{
		CaseID:             caseID,
		CaseKind:           positiveCaseKind,
		Stage:              "complete",
		DeviceName:         device.CDI.DeviceName,
		DeviceID:           device.DeviceID,
		CardID:             device.CardID,
		PartitionID:        device.PartitionID,
		UUID:               device.UUID,
		CardUUID:           device.CardUUID,
		Model:              device.Model,
		Profile:            device.Profile,
		MemoryMiB:          device.MemoryMiB,
		SliceCount:         device.SliceCount,
		ComputeSlices:      device.ComputeSlices,
		AttributeDomain:    domain,
		ProviderAttributes: formatAttributes(device.Attributes),
		SliceAttributes:    formatAttributes(sliceAttributes(device, domain)),
		ClaimSelector:      formatAttributes(exactClaimSelector(device, domain)),
		ClaimGeneration:    claimGeneration,
		SliceGeneration:    claimGeneration,
		CDIKind:            device.CDI.Kind,
		CDIDeviceName:      device.CDI.DeviceName,
		CDIQualifiedName:   device.CDI.QualifiedName,
		ErrorKind:          "none",
	}
}

func selectorNegativeRow(caseID string, device deviceprovider.ResolvedDevice, domain string, sliceAttrs, selector map[string]string, claimGen, sliceGen int64, errorKind string) row {
	r := rowFromResolved(caseID, device, domain)
	r.CaseKind = negativeCaseKind
	r.Stage = "selector"
	r.ClaimGeneration = claimGen
	r.SliceGeneration = sliceGen
	r.SliceAttributes = formatAttributes(sliceAttrs)
	r.ClaimSelector = formatAttributes(selector)
	r.SelectorMatch = matchesClaim(sliceAttrs, selector, claimGen, sliceGen)
	r.Rejected = !r.SelectorMatch
	if r.SelectorMatch {
		r.ErrorStage = ""
		r.ErrorKind = "none"
	} else {
		r.ErrorStage = "selector"
		r.ErrorKind = errorKind
	}
	r.OracleViolation = oracleViolation(r)
	r.Verdict = verdict(r.OracleViolation)
	return r
}

func duplicateUUIDRow(profiles *deviceprovider.ProfileSet, snapshot deviceprovider.Snapshot, domain string) (row, error) {
	mutated := cloneSnapshot(snapshot)
	partitionIndexes := make([]int, 0, 2)
	for index, device := range mutated.Devices {
		if device.PartitionID != "" {
			partitionIndexes = append(partitionIndexes, index)
		}
	}
	if len(partitionIndexes) < 2 {
		return row{}, fmt.Errorf("duplicate UUID control needs two MIG partitions")
	}
	mutated.Devices[partitionIndexes[1]].UUID = mutated.Devices[partitionIndexes[0]].UUID
	_, resolveErr := profiles.ResolveSnapshot(mutated)
	return negativeResolveRow("duplicate_uuid", domain, resolveErr), nil
}

func unknownProfileRow(profiles *deviceprovider.ProfileSet, snapshot deviceprovider.Snapshot, domain string) (row, error) {
	mutated := cloneSnapshot(snapshot)
	index := firstPartitionIndex(mutated)
	if index < 0 {
		return row{}, fmt.Errorf("unknown profile control needs a MIG partition")
	}
	mutated.Devices[index].Attributes["mig_profile"] = "9g.99gb"
	_, resolveErr := profiles.ResolveSnapshot(mutated)
	return negativeResolveRow("unknown_profile", domain, resolveErr), nil
}

func overCapacityGeometryRow(profiles *deviceprovider.ProfileSet, snapshot deviceprovider.Snapshot, domain string) (row, error) {
	mutated := cloneSnapshot(snapshot)
	index := firstPartitionIndex(mutated)
	if index < 0 {
		return row{}, fmt.Errorf("over-capacity control needs a MIG partition")
	}
	// Reassign one GPU 0 partition to the largest profile while the card's
	// other partitions remain, so the aggregate geometry exceeds the model.
	mutated.Devices[index].Attributes["mig_profile"] = "7g.40gb"
	mutated.Devices[index].MemoryMiB = 40960
	mutated.Devices[index].SliceCount = 1
	_, resolveErr := profiles.ResolveSnapshot(mutated)
	return negativeResolveRow("over_capacity_geometry", domain, resolveErr), nil
}

func negativeResolveRow(caseID, domain string, resolveErr error) row {
	kind := classifyResolveError(resolveErr)
	stage := stageForErrorKind(kind)
	r := row{
		CaseID:          caseID,
		CaseKind:        negativeCaseKind,
		Stage:           stage,
		AttributeDomain: domain,
		Rejected:        resolveErr != nil,
		ErrorStage:      stage,
		ErrorKind:       kind,
	}
	if resolveErr == nil {
		r.Stage = "complete"
		r.ErrorStage = ""
		r.ErrorKind = "none"
	}
	r.OracleViolation = oracleViolation(r)
	r.Verdict = verdict(r.OracleViolation)
	return r
}

func classifyResolveError(err error) string {
	switch {
	case err == nil:
		return "none"
	case errors.Is(err, deviceprovider.ErrDuplicateUUID):
		return "duplicate_uuid"
	case errors.Is(err, deviceprovider.ErrUnknownProfile):
		return "unknown_profile"
	case errors.Is(err, deviceprovider.ErrInvalidGeometry):
		return "over_capacity_geometry"
	case errors.Is(err, deviceprovider.ErrUnknownModel):
		return "unknown_model"
	case errors.Is(err, deviceprovider.ErrInvalidPartition):
		return "invalid_partition"
	case errors.Is(err, deviceprovider.ErrInvalidIdentity):
		return "invalid_identity"
	default:
		return "other_error"
	}
}

func stageForErrorKind(kind string) string {
	switch kind {
	case "unknown_profile", "over_capacity_geometry":
		return "profile"
	default:
		return "resolve"
	}
}

func sliceAttributes(device deviceprovider.ResolvedDevice, domain string) map[string]string {
	attributes := cloneStringMap(device.Attributes)
	attributes[domain+"/type"] = "fake-gpu"
	attributes[domain+"/node"] = device.Node
	attributes[domain+"/device_id"] = device.CDI.DeviceName
	attributes[domain+"/card_uuid"] = device.CardUUID
	if device.PCIAddress != "" {
		attributes[domain+"/card_pci_address"] = device.PCIAddress
	}
	return attributes
}

func exactClaimSelector(device deviceprovider.ResolvedDevice, domain string) map[string]string {
	selector := map[string]string{
		domain + "/type":      "fake-gpu",
		domain + "/node":      device.Node,
		domain + "/device_id": device.CDI.DeviceName,
		domain + "/card_id":   device.CardID,
		domain + "/card_uuid": device.CardUUID,
		domain + "/form":      string(device.Form),
		domain + "/profile":   device.Profile,
	}
	if device.PartitionID != "" {
		selector[domain+"/partition_id"] = device.PartitionID
		selector[domain+"/mig_profile"] = device.Profile
	}
	return selector
}

func matchExactSelector(attributes, selector map[string]string) bool {
	if len(selector) == 0 {
		return false
	}
	for key, want := range selector {
		got, ok := attributes[key]
		if !ok || got != want {
			return false
		}
	}
	return true
}

func matchesClaim(attributes, selector map[string]string, claimGen, sliceGen int64) bool {
	if claimGen <= 0 || sliceGen <= 0 {
		return false
	}
	if claimGen != sliceGen {
		return false
	}
	return matchExactSelector(attributes, selector)
}

func formatAttributes(attributes map[string]string) string {
	keys := make([]string, 0, len(attributes))
	for key := range attributes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, key+"="+attributes[key])
	}
	return strings.Join(parts, ";")
}

func cloneStringMap(source map[string]string) map[string]string {
	cloned := make(map[string]string, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func cloneSnapshot(snapshot deviceprovider.Snapshot) deviceprovider.Snapshot {
	cloned := deviceprovider.Snapshot{
		ObservedAtMillis: snapshot.ObservedAtMillis,
		Devices:          make([]deviceprovider.Device, len(snapshot.Devices)),
	}
	for index, device := range snapshot.Devices {
		cloned.Devices[index] = device
		cloned.Devices[index].Attributes = cloneStringMap(device.Attributes)
	}
	return cloned
}

func firstPartitionIndex(snapshot deviceprovider.Snapshot) int {
	for index, device := range snapshot.Devices {
		if device.PartitionID != "" {
			return index
		}
	}
	return -1
}

func findResolved(resolved []deviceprovider.ResolvedDevice, deviceName string) (deviceprovider.ResolvedDevice, bool) {
	for _, device := range resolved {
		if device.CDI.DeviceName == deviceName {
			return device, true
		}
	}
	return deviceprovider.ResolvedDevice{}, false
}

func oracleViolation(r row) int {
	if r.AttributeDomain == "" {
		return 1
	}
	switch r.CaseID {
	case "duplicate_uuid":
		if r.CaseKind != negativeCaseKind || r.Stage != "resolve" || !r.Rejected || r.ErrorStage != "resolve" || r.ErrorKind != "duplicate_uuid" || r.SelectorMatch {
			return 1
		}
	case "unknown_profile":
		if r.CaseKind != negativeCaseKind || r.Stage != "profile" || !r.Rejected || r.ErrorStage != "profile" || r.ErrorKind != "unknown_profile" || r.SelectorMatch {
			return 1
		}
	case "over_capacity_geometry":
		if r.CaseKind != negativeCaseKind || r.Stage != "profile" || !r.Rejected || r.ErrorStage != "profile" || r.ErrorKind != "over_capacity_geometry" || r.SelectorMatch {
			return 1
		}
	case "generation_change":
		if r.CaseKind != negativeCaseKind || r.Stage != "selector" || !r.Rejected || r.ErrorStage != "selector" || r.ErrorKind != "generation_mismatch" || r.SelectorMatch || r.ClaimGeneration != 1 || r.SliceGeneration != 2 {
			return 1
		}
	case "wrong_selector":
		if r.CaseKind != negativeCaseKind || r.Stage != "selector" || !r.Rejected || r.ErrorStage != "selector" || r.ErrorKind != "selector_mismatch" || r.SelectorMatch || r.ClaimGeneration != 1 || r.SliceGeneration != 1 {
			return 1
		}
	default:
		if r.CaseKind != positiveCaseKind || r.Stage != "complete" || r.Rejected || r.ErrorStage != "" || r.ErrorKind != "none" || !r.SelectorMatch {
			return 1
		}
		if r.DeviceName == "" || r.DeviceName != r.CDIDeviceName || r.Profile == "" {
			return 1
		}
		if r.CDIKind != expectedCDIKind || r.CDIQualifiedName != r.CDIKind+"="+r.CDIDeviceName {
			return 1
		}
		if r.ProviderAttributes == "" || r.SliceAttributes == "" || r.ClaimSelector == "" {
			return 1
		}
	}
	return 0
}

func verdict(violation int) string {
	if violation == 0 {
		return "pass"
	}
	return "fail"
}

func validateCriteria(rows []row) error {
	wantRows := len(expectedPositiveCases) + len(expectedNegativeCases)
	if len(rows) != wantRows {
		return fmt.Errorf("got %d rows, want %d", len(rows), wantRows)
	}
	expectedOrder := append(append([]string(nil), expectedPositiveCases...), expectedNegativeCases...)
	byCase := make(map[string]row, len(rows))
	for index, r := range rows {
		if r.CaseID != expectedOrder[index] {
			return fmt.Errorf("row %d case_id=%q, want %q", index, r.CaseID, expectedOrder[index])
		}
		if r.OracleViolation != 0 || r.Verdict != "pass" || oracleViolation(r) != 0 {
			return fmt.Errorf("row %s failed oracle: %+v", r.CaseID, r)
		}
		if r.AttributeDomain != expectedDomain {
			return fmt.Errorf("row %s attribute domain=%q, want %q", r.CaseID, r.AttributeDomain, expectedDomain)
		}
		if _, duplicate := byCase[r.CaseID]; duplicate {
			return fmt.Errorf("duplicate case_id %q", r.CaseID)
		}
		byCase[r.CaseID] = r
	}
	positiveCount, negativeCount := 0, 0
	for _, r := range rows {
		switch r.CaseKind {
		case positiveCaseKind:
			positiveCount++
		case negativeCaseKind:
			negativeCount++
		default:
			return fmt.Errorf("row %s has unknown case_kind %q", r.CaseID, r.CaseKind)
		}
	}
	if positiveCount != len(expectedPositiveCases) || negativeCount != len(expectedNegativeCases) {
		return fmt.Errorf("positive=%d negative=%d, want %d/%d", positiveCount, negativeCount, len(expectedPositiveCases), len(expectedNegativeCases))
	}

	for caseID, expectation := range positiveExpectations {
		r, ok := byCase[caseID]
		if !ok {
			return fmt.Errorf("missing positive case %q", caseID)
		}
		if r.Profile != expectation.profile || r.MemoryMiB != expectation.memoryMiB ||
			r.SliceCount != expectation.slices || r.ComputeSlices != expectation.compute ||
			r.CDIQualifiedName != expectation.qualified {
			return fmt.Errorf("positive case %s = profile %q memory %d slices %d compute %d qualified %q, want %+v",
				caseID, r.Profile, r.MemoryMiB, r.SliceCount, r.ComputeSlices, r.CDIQualifiedName, expectation)
		}
		for _, required := range []string{
			expectedDomain + "/type=fake-gpu",
			expectedDomain + "/node=" + fixtureNode,
			expectedDomain + "/device_id=" + r.DeviceName,
			expectedDomain + "/card_id=" + r.CardID,
			expectedDomain + "/card_uuid=" + r.CardUUID,
			expectedDomain + "/profile=" + r.Profile,
		} {
			if !strings.Contains(r.SliceAttributes, required) {
				return fmt.Errorf("positive case %s slice attributes miss %q: %s", caseID, required, r.SliceAttributes)
			}
			if !strings.Contains(r.ClaimSelector, required) {
				return fmt.Errorf("positive case %s claim selector misses %q: %s", caseID, required, r.ClaimSelector)
			}
		}
		if r.PartitionID != "" {
			for _, required := range []string{
				expectedDomain + "/partition_id=" + r.PartitionID,
				expectedDomain + "/mig_profile=" + r.Profile,
			} {
				if !strings.Contains(r.SliceAttributes, required) || !strings.Contains(r.ClaimSelector, required) {
					return fmt.Errorf("positive MIG case %s misses %q", caseID, required)
				}
			}
		}
	}

	negativeExpectations := map[string]struct {
		stage            string
		errorKind        string
		claimGen         int64
		sliceGen         int64
		selectorFragment string
	}{
		"duplicate_uuid":         {stage: "resolve", errorKind: "duplicate_uuid"},
		"unknown_profile":        {stage: "profile", errorKind: "unknown_profile"},
		"over_capacity_geometry": {stage: "profile", errorKind: "over_capacity_geometry"},
		"generation_change":      {stage: "selector", errorKind: "generation_mismatch", claimGen: 1, sliceGen: 2},
		"wrong_selector":         {stage: "selector", errorKind: "selector_mismatch", claimGen: 1, sliceGen: 1, selectorFragment: expectedDomain + "/partition_id=mig-0-9"},
	}
	for caseID, expectation := range negativeExpectations {
		r, ok := byCase[caseID]
		if !ok {
			return fmt.Errorf("missing negative case %q", caseID)
		}
		if r.CaseKind != negativeCaseKind || r.Stage != expectation.stage || !r.Rejected ||
			r.ErrorStage != expectation.stage || r.ErrorKind != expectation.errorKind || r.SelectorMatch {
			return fmt.Errorf("negative case %s = %+v, want stage %q error %q rejected", caseID, r, expectation.stage, expectation.errorKind)
		}
		if expectation.claimGen != 0 && (r.ClaimGeneration != expectation.claimGen || r.SliceGeneration != expectation.sliceGen) {
			return fmt.Errorf("negative case %s generations = %d/%d, want %d/%d",
				caseID, r.ClaimGeneration, r.SliceGeneration, expectation.claimGen, expectation.sliceGen)
		}
		if expectation.selectorFragment != "" && !strings.Contains(r.ClaimSelector, expectation.selectorFragment) {
			return fmt.Errorf("negative case %s claim selector misses %q: %s", caseID, expectation.selectorFragment, r.ClaimSelector)
		}
	}
	return nil
}

func (r row) record() []string {
	return []string{
		r.CaseID,
		r.CaseKind,
		r.Stage,
		r.DeviceName,
		r.DeviceID,
		r.CardID,
		r.PartitionID,
		r.UUID,
		r.CardUUID,
		r.Model,
		r.Profile,
		strconv.FormatInt(r.MemoryMiB, 10),
		strconv.Itoa(r.SliceCount),
		strconv.Itoa(r.ComputeSlices),
		r.AttributeDomain,
		r.ProviderAttributes,
		r.SliceAttributes,
		r.ClaimSelector,
		strconv.FormatInt(r.ClaimGeneration, 10),
		strconv.FormatInt(r.SliceGeneration, 10),
		strconv.FormatBool(r.SelectorMatch),
		r.CDIKind,
		r.CDIDeviceName,
		r.CDIQualifiedName,
		strconv.FormatBool(r.Rejected),
		r.ErrorStage,
		r.ErrorKind,
		strconv.Itoa(r.OracleViolation),
		r.Verdict,
	}
}

func renderCSV(rows []row) ([]byte, error) {
	var buffer bytes.Buffer
	writer := csv.NewWriter(&buffer)
	if err := writer.Write(csvHeader); err != nil {
		return nil, err
	}
	for _, r := range rows {
		if err := writer.Write(r.record()); err != nil {
			return nil, err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func writeCSV(path string, rows []row) error {
	data, err := renderCSV(rows)
	if err != nil {
		return err
	}
	if directory := filepath.Dir(path); directory != "." {
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0o644)
}
