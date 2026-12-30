package leaseagent

import (
	"reflect"
	"sync"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestConcurrentTerminalEvidencePlanAndRetryStayStable(t *testing.T) {
	source := NewStaticDeviceReleaseSource()
	source.SetRelease("lease-1", 0)
	agent := newAgent(t, Policy{
		RequireTerminalEvidence: true,
		EvidenceMaxAgeMillis:    5000,
		RetryBaseMillis:         100,
		RetryMaxMillis:          400,
	})
	agent.SetDeviceReleaseSource(source)
	lease := activeLease("lease-1", "uid-1")
	pods := []PodObservation{{UID: "uid-1", Phase: PodSucceeded}}

	const workers = 8
	actions := make([]Action, workers)
	failures := make(chan string, workers)
	start := make(chan struct{})
	var waitGroup sync.WaitGroup
	for index := 0; index < workers; index++ {
		waitGroup.Add(1)
		go func(index int) {
			defer waitGroup.Done()
			<-start
			planned := agent.Plan(200, []model.Lease{lease}, pods)
			if len(planned) != 1 {
				failures <- "plan did not return exactly one action"
				return
			}
			actions[index] = planned[0]
		}(index)
	}
	close(start)
	waitGroup.Wait()
	close(failures)
	for failure := range failures {
		t.Fatalf("concurrent terminal plan: %s", failure)
	}
	first := actions[0]
	if first.Kind != ActionComplete || first.LeaseID != "lease-1" || first.PodUID != "uid-1" ||
		first.BlockedReason != "" || first.Evidence == nil {
		t.Fatalf("planned terminal action = %+v, want executable complete with evidence", first)
	}
	if first.Evidence.PodGoneAtMillis != 200 || first.Evidence.DeviceReleasedAtMillis != 200 ||
		first.Evidence.ObservedAtMillis != 200 || !first.Evidence.PodGone || !first.Evidence.DeviceReleased ||
		first.Evidence.LeaseID != "lease-1" || first.Evidence.PodUID != "uid-1" {
		t.Fatalf("planned terminal evidence = %+v, want both facts at 200", first.Evidence)
	}
	for index := 1; index < workers; index++ {
		if !reflect.DeepEqual(actions[index], first) {
			t.Fatalf("concurrent plan %d = %+v, want identical action %+v", index, actions[index], first)
		}
	}

	delays := make(chan int64, workers)
	start = make(chan struct{})
	for index := 0; index < workers; index++ {
		waitGroup.Add(1)
		go func() {
			defer waitGroup.Done()
			<-start
			delays <- agent.Resolve(200, first, errTest)
		}()
	}
	close(start)
	waitGroup.Wait()
	close(delays)
	for delay := range delays {
		if delay < 100 || delay > 400 {
			t.Fatalf("concurrent retry delay = %d, want within [100,400]", delay)
		}
	}
	if got := agent.Plan(200, []model.Lease{lease}, pods); len(got) != 0 {
		t.Fatalf("plan during retry backoff = %+v, want none", got)
	}
	retried := agent.Plan(1000, []model.Lease{lease}, pods)
	if len(retried) != 1 {
		t.Fatalf("plan after retry backoff = %+v, want one action", retried)
	}
	if retried[0].Kind != first.Kind || retried[0].RequestID != first.RequestID {
		t.Fatalf("retried action = %+v, want stable kind/request ID from %+v", retried[0], first)
	}
	if retried[0].Evidence == nil || retried[0].Evidence.PodGoneAtMillis != first.Evidence.PodGoneAtMillis ||
		retried[0].Evidence.DeviceReleasedAtMillis != first.Evidence.DeviceReleasedAtMillis {
		t.Fatalf("retried evidence = %+v, want stable evidence from %+v", retried[0].Evidence, first.Evidence)
	}
	if delay := agent.Resolve(1000, retried[0], nil); delay != 0 {
		t.Fatalf("successful resolve delay = %d, want 0", delay)
	}
	terminal := lease
	terminal.State = model.LeaseReleased
	if got := agent.Plan(1100, []model.Lease{terminal}, pods); len(got) != 0 {
		t.Fatalf("terminal lease plan = %+v, want none", got)
	}
}
