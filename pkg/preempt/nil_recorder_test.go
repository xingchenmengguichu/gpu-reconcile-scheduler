package preempt

import (
	"testing"
)

func TestExecutePreemptionWithoutRecorder(t *testing.T) {
	tx := newPreemptFixture(t)
	tx.exec.Recorder = nil
	result, err := Execute(tx.exec, tx.req, tx.plan, tx.placement, 100)
	if err != nil {
		t.Fatalf("Execute with nil recorder: %v", err)
	}
	if result.LeaseID == "" || len(result.Evicted) != len(tx.plan.Order) {
		t.Fatalf("unexpected result: %+v", result)
	}
}
