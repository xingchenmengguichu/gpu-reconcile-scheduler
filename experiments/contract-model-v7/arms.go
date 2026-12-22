package main

import "fmt"

const (
	modelPodDeletePrecondition    = "pod_delete_precondition"
	modelClaimDeletePrecondition  = "claim_delete_precondition"
	modelClaimCleanupPrecondition = "claim_cleanup_precondition"
)

const (
	counterPodDeletePrecondition    = "pod_delete_precondition_violation"
	counterClaimDeletePrecondition  = "claim_delete_precondition_violation"
	counterClaimCleanupPrecondition = "claim_cleanup_precondition_violation"
)

var counterNames = []string{
	counterPodDeletePrecondition,
	counterClaimDeletePrecondition,
	counterClaimCleanupPrecondition,
}

var modelCounters = map[string]string{
	modelPodDeletePrecondition:    counterPodDeletePrecondition,
	modelClaimDeletePrecondition:  counterClaimDeletePrecondition,
	modelClaimCleanupPrecondition: counterClaimCleanupPrecondition,
}

func knownCounter(name string) bool {
	for _, known := range counterNames {
		if known == name {
			return true
		}
	}
	return false
}

const (
	armContract = "contract"

	armDeleteByName          = "mutant_delete_by_name"
	armIgnoreUIDPrecondition = "mutant_ignore_uid_precondition"
	armEmptyUIDDeletes       = "mutant_empty_uid_deletes"
	armTrustObservedUID      = "mutant_trust_observed_uid"
	armConflictFailOpen      = "mutant_conflict_fail_open"
	armSkipDelete            = "mutant_skip_delete"
)

var deleteMutantArms = []string{
	armDeleteByName,
	armIgnoreUIDPrecondition,
	armEmptyUIDDeletes,
	armTrustObservedUID,
	armConflictFailOpen,
	armSkipDelete,
}

type modelRun func(arm string) (searchStats, error)

type armSpec struct {
	Model            string
	Arm              string
	ExpectsViolation bool
	Run              modelRun
}

func contractArm(model string, run modelRun) armSpec {
	return armSpec{Model: model, Arm: armContract, Run: run}
}

func expectedViolationArm(model, arm string, run modelRun) armSpec {
	return armSpec{Model: model, Arm: arm, ExpectsViolation: true, Run: run}
}

func registeredArms(model string, run modelRun) []armSpec {
	specs := []armSpec{contractArm(model, run)}
	for _, arm := range deleteMutantArms {
		specs = append(specs, expectedViolationArm(model, arm, run))
	}
	return specs
}

var armSpecs = func() []armSpec {
	specs := make([]armSpec, 0, 3*(len(deleteMutantArms)+1))
	specs = append(specs, registeredArms(modelPodDeletePrecondition, runPodDeletePrecondition)...)
	specs = append(specs, registeredArms(modelClaimDeletePrecondition, runClaimDeletePrecondition)...)
	specs = append(specs, registeredArms(modelClaimCleanupPrecondition, runClaimCleanupPrecondition)...)
	return specs
}()

func checkArmName(model, arm string) error {
	switch model {
	case modelPodDeletePrecondition, modelClaimDeletePrecondition, modelClaimCleanupPrecondition:
		if arm == armContract {
			return nil
		}
		for _, known := range deleteMutantArms {
			if arm == known {
				return nil
			}
		}
	}
	return fmt.Errorf("unknown %s arm %q", model, arm)
}
