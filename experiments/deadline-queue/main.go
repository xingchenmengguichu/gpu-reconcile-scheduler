// Command deadline-queue compares five local admission-pending queue ordering
// models on deterministic synthetic traces with optional multi-pod gangs,
// priority mixes, and deadline-bearing pods. The arms are local simplified
// models, not AdmiRL and not upstream scheduler implementations.
package main

import (
	"encoding/csv"
	"flag"
	"fmt"
	"hash/fnv"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"sort"
	"strconv"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/gang"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/replay"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

const (
	cardMemoryMiB            = int64(4_096)
	cardSliceCount           = 8
	cardsPerNode             = 8
	ticks                    = 60
	arrivalTicks             = 20
	hiddenHoldTicks          = 10
	sensitiveEvery           = 10
	gateMarginMiB            = int64(128)
	starvationThresholdTicks = 15
	agingPriorityWeight      = 10
	gangSize                 = 5
	gangBlockPods            = 20
)

var (
	podSizes = []int64{256, 512, 1_024}

	tenantPlan    = []string{"a", "a", "a", "a", "a", "b", "b", "b", "c", "c"}
	tenantTargets = map[string]float64{"a": 50, "b": 30, "c": 20}

	scoringWeights = scoring.Weights{Interference: 1, Gap: 1, Packing: 0.5}

	loads = []load{
		{name: "light", cards: 80, pods: 500, hold: 256},
		{name: "medium", cards: 40, pods: 1_000, hold: 512},
		{name: "tight", cards: 20, pods: 1_000, hold: 512},
	}

	gangMixes     = []string{"none", "gang25"}
	priorityMixes = []string{"uniform", "skewed"}
	armNames      = []string{"fifo", "priority", "aging", "edf", "protected_front_model"}
	seeds         = []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20}
)

type load struct {
	name  string
	cards int
	pods  int
	hold  int64
}

type request struct {
	ID          string
	PodIndexes  []int
	Arrival     int
	Priority    int
	Deadline    int
	LatestStart int
}

type tracePod struct {
	Pod      model.Pod
	Arrival  int
	Duration int
}

type trace struct {
	Requests []request
	Pods     []tracePod
}

type rawRow struct {
	load                string
	gangMix             string
	priorityMix         string
	arm                 string
	seed                int64
	requests            int
	pods                int
	started             int
	completed           int
	startupFailures     int
	deadlineMisses      int
	jctP50              float64
	jctP95              float64
	maxWait             int
	p95Wait             int
	holBlocked          int
	lowPriorityPods     int
	lowPriorityMaxWait  int
	lowPriorityStarved  int
	throughput          float64
	tenantShareDevPP    float64
	activeTenantDevPP   float64
	invariantViolations int
}

var rawHeader = []string{
	"load", "gang_mix", "priority_mix", "arm", "seed", "requests", "pods",
	"started", "completed", "startup_failures", "deadline_misses",
	"jct_p50_ticks", "jct_p95_ticks", "max_wait_ticks", "p95_wait_ticks",
	"hol_blocked_ticks", "low_priority_pods", "low_priority_max_wait_ticks",
	"low_priority_starvation_count", "throughput_pods_per_tick",
	"tenant_share_dev_pp", "active_tenant_share_dev_pp", "invariant_violations",
}

func main() {
	outPath := flag.String("out", "experiments/deadline-queue/data/deadline-queue.csv", "raw CSV output")
	flag.Parse()

	rows := runMatrix()
	if err := writeCSV(*outPath, rows); err != nil {
		fmt.Fprintln(os.Stderr, "deadline-queue:", err)
		os.Exit(1)
	}
	fmt.Printf("wrote %d rows to %s\n", len(rows), *outPath)
}

func runMatrix() []rawRow {
	rows := make([]rawRow, 0, len(loads)*len(gangMixes)*len(priorityMixes)*len(armNames)*len(seeds))
	for _, load := range loads {
		for _, gangMix := range gangMixes {
			for _, priorityMix := range priorityMixes {
				for _, seed := range seeds {
					tr := buildTrace(load, gangMix, priorityMix, seed)
					for _, arm := range armNames {
						rows = append(rows, runArm(load, gangMix, priorityMix, arm, seed, tr))
					}
				}
			}
		}
	}
	return rows
}

func buildTrace(load load, gangMix, priorityMix string, seed int64) trace {
	hasher := fnv.New64a()
	_, _ = fmt.Fprintf(hasher, "deadline-queue/%s/%s/%s/%d", load.name, gangMix, priorityMix, seed)
	rng := rand.New(rand.NewSource(int64(hasher.Sum64())))

	tr := trace{
		Requests: make([]request, 0, load.pods),
		Pods:     make([]tracePod, 0, load.pods),
	}
	arrivalForPod := func(podIndex int) int {
		return podIndex * arrivalTicks / load.pods
	}
	appendRequest := func(podIndexes []int, arrival int) {
		priority := 0
		if priorityMix == "skewed" {
			roll := rng.Intn(100)
			switch {
			case roll < 70:
				priority = 0
			case roll < 90:
				priority = 1
			default:
				priority = 2
			}
		}
		deadline := 0
		maxDuration := 0
		for _, podIndex := range podIndexes {
			size := podSizes[rng.Intn(len(podSizes))]
			duration := 2 + rng.Intn(9)
			deadlineRoll := rng.Intn(100)
			podDeadline := 0
			if deadlineRoll < 50 {
				offset := 10 + rng.Intn(11)
				podDeadline = arrival + offset
			}
			if podDeadline > 0 && (deadline == 0 || podDeadline < deadline) {
				deadline = podDeadline
			}
			if duration > maxDuration {
				maxDuration = duration
			}
			tr.Pods = append(tr.Pods, tracePod{
				Pod: model.Pod{
					ID:             fmt.Sprintf("pod-%04d", podIndex),
					Slices:         1,
					MemoryMiB:      size,
					DurationMillis: int64(duration),
					SubmitMillis:   int64(arrival),
					DeadlineMillis: int64(podDeadline),
					Priority:       priority,
					Tenant:         tenantPlan[podIndex%len(tenantPlan)],
					Sensitive:      podIndex%sensitiveEvery == 0,
				},
				Arrival:  arrival,
				Duration: duration,
			})
		}
		latestStart := 0
		if deadline > 0 {
			latestStart = deadline - maxDuration
		}
		tr.Requests = append(tr.Requests, request{
			ID:          fmt.Sprintf("req-%04d", len(tr.Requests)),
			PodIndexes:  append([]int(nil), podIndexes...),
			Arrival:     arrival,
			Priority:    priority,
			Deadline:    deadline,
			LatestStart: latestStart,
		})
	}

	if gangMix == "none" {
		for podIndex := 0; podIndex < load.pods; podIndex++ {
			appendRequest([]int{podIndex}, arrivalForPod(podIndex))
		}
		return tr
	}
	for base := 0; base < load.pods; base += gangBlockPods {
		gangIndexes := make([]int, 0, gangSize)
		for offset := 0; offset < gangSize && base+offset < load.pods; offset++ {
			gangIndexes = append(gangIndexes, base+offset)
		}
		if len(gangIndexes) == gangSize {
			appendRequest(gangIndexes, arrivalForPod(base))
		} else {
			for _, podIndex := range gangIndexes {
				appendRequest([]int{podIndex}, arrivalForPod(podIndex))
			}
		}
		for podIndex := base + gangSize; podIndex < base+gangBlockPods && podIndex < load.pods; podIndex++ {
			appendRequest([]int{podIndex}, arrivalForPod(podIndex))
		}
	}
	return tr
}

type activePod struct {
	leaseID  string
	podIndex int
	endTick  int
}

type runState struct {
	load        load
	arm         string
	seed        int64
	tr          trace
	dir         *directory.Directory
	exec        *execute.Executor
	gate        reconcile.Gate
	checker     feasibility.Checker
	pending     []int
	nextRequest int

	completions []activePod
	podStart    []int
	podComplete []int

	startupFailures     int
	invariantViolations int
	holBlocked          int
	activeTenantMemory  map[string]int64
	activeDeviationSum  float64
	activeTicks         int
}

func runArm(load load, gangMix, priorityMix, arm string, seed int64, tr trace) rawRow {
	cards := initialCards(load.cards, load.hold)
	dir := directory.New(cards)
	state := &runState{
		load:               load,
		arm:                arm,
		seed:               seed,
		tr:                 tr,
		dir:                dir,
		exec:               &execute.Executor{Directory: dir, Leases: lease.New(), Recorder: &evaluate.Recorder{}},
		gate:               reconcile.Gate{MarginMiB: gateMarginMiB},
		checker:            feasibility.Checker{},
		pending:            make([]int, 0, len(tr.Requests)),
		completions:        make([]activePod, 0, len(tr.Pods)),
		podStart:           make([]int, len(tr.Pods)),
		podComplete:        make([]int, len(tr.Pods)),
		activeTenantMemory: make(map[string]int64),
	}
	for i := range state.podStart {
		state.podStart[i] = -1
		state.podComplete[i] = -1
	}
	for tick := 0; tick < ticks; tick++ {
		if tick == hiddenHoldTicks {
			releaseHold(dir, tick, load.hold)
		}
		state.completeAt(tick)
		for state.nextRequest < len(tr.Requests) && tr.Requests[state.nextRequest].Arrival <= tick {
			state.pending = append(state.pending, state.nextRequest)
			state.nextRequest++
		}
		if len(state.pending) > 0 {
			state.orderPending(tick)
			state.scanPending(tick)
		}
		state.sampleActiveTenants()
	}
	row := state.summary()
	row.load = load.name
	row.gangMix = gangMix
	row.priorityMix = priorityMix
	row.arm = arm
	row.seed = seed
	return row
}

func initialCards(count int, hold int64) []model.Card {
	cards := make([]model.Card, count)
	for i := range cards {
		cards[i] = model.Card{
			ID:               fmt.Sprintf("card-%02d", i),
			Node:             fmt.Sprintf("node-%d", i/cardsPerNode),
			Form:             model.FormTimeSlice,
			SliceCount:       cardSliceCount,
			MemoryMiB:        cardMemoryMiB,
			DeclaredFreeMiB:  cardMemoryMiB,
			MeasuredFreeMiB:  cardMemoryMiB - hold,
			MeasuredUsedMiB:  hold,
			MeasuredAtMillis: 0,
		}
	}
	return cards
}

func releaseHold(dir *directory.Directory, tick int, hold int64) {
	dir.SetTime(int64(tick))
	for _, card := range dir.Snapshot().Cards {
		dir.SetMeasured(card.ID, card.MeasuredFreeMiB+hold, card.MeasuredUsedMiB-hold)
	}
}

func (s *runState) completeAt(tick int) {
	keep := s.completions[:0]
	for _, completion := range s.completions {
		if completion.endTick <= tick {
			if l, ok := s.exec.Leases.Get(completion.leaseID); !ok || l.State != model.LeaseActive {
				s.invariantViolations++
			}
			if !s.exec.Complete(completion.leaseID, int64(tick)) {
				s.invariantViolations++
			} else if l, ok := s.exec.Leases.Get(completion.leaseID); !ok ||
				(l.State != model.LeaseReleased && l.State != model.LeaseExpired && l.State != model.LeaseFailed) {
				s.invariantViolations++
			}
			if s.podComplete[completion.podIndex] != -1 {
				s.invariantViolations++
			}
			s.podComplete[completion.podIndex] = tick
			s.removeActivePod(completion.podIndex)
			continue
		}
		keep = append(keep, completion)
	}
	s.completions = keep
}

func (s *runState) orderPending(tick int) {
	sort.SliceStable(s.pending, func(i, j int) bool {
		return requestLess(s.arm, s.tr.Requests[s.pending[i]], s.tr.Requests[s.pending[j]], tick)
	})
}

func requestLess(arm string, left, right request, now int) bool {
	switch arm {
	case "fifo", "protected_front_model":
		return fifoLess(left, right)
	case "priority":
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		return fifoLess(left, right)
	case "aging":
		leftWait := now - left.Arrival
		if leftWait < 0 {
			leftWait = 0
		}
		rightWait := now - right.Arrival
		if rightWait < 0 {
			rightWait = 0
		}
		leftScore := left.Priority*agingPriorityWeight + leftWait
		rightScore := right.Priority*agingPriorityWeight + rightWait
		if leftScore != rightScore {
			return leftScore > rightScore
		}
		return fifoLess(left, right)
	case "edf":
		leftHasDeadline := left.Deadline > 0
		rightHasDeadline := right.Deadline > 0
		if leftHasDeadline != rightHasDeadline {
			return leftHasDeadline
		}
		if leftHasDeadline {
			if left.Deadline != right.Deadline {
				return left.Deadline < right.Deadline
			}
			if left.LatestStart != right.LatestStart {
				return left.LatestStart < right.LatestStart
			}
			return fifoLess(left, right)
		}
		if left.Priority != right.Priority {
			return left.Priority > right.Priority
		}
		return fifoLess(left, right)
	default:
		return fifoLess(left, right)
	}
}

func fifoLess(left, right request) bool {
	if left.Arrival != right.Arrival {
		return left.Arrival < right.Arrival
	}
	return left.ID < right.ID
}

func (s *runState) scanPending(tick int) {
	pendingAtStart := len(s.pending)
	frontFailed := false
	admittedThisTick := false
	remaining := make([]int, 0, len(s.pending))
	stopped := false
	for position, requestIndex := range s.pending {
		if stopped {
			remaining = append(remaining, requestIndex)
			continue
		}
		ok, violations := s.attempt(requestIndex, tick)
		s.invariantViolations += violations
		if position == 0 {
			frontFailed = !ok
		}
		if ok {
			admittedThisTick = true
			continue
		}
		remaining = append(remaining, requestIndex)
		if s.arm == "protected_front_model" && len(s.tr.Requests[requestIndex].PodIndexes) > 1 {
			continue
		}
		stopped = true
	}
	s.pending = remaining
	if pendingAtStart >= 2 && frontFailed && !admittedThisTick {
		s.holBlocked++
	}
}

func (s *runState) attempt(requestIndex, tick int) (bool, int) {
	request := s.tr.Requests[requestIndex]
	if len(request.PodIndexes) == 1 {
		return s.attemptSingle(request, tick)
	}
	return s.attemptGang(request, tick)
}

func (s *runState) attemptSingle(request request, tick int) (bool, int) {
	podIndex := request.PodIndexes[0]
	tracePod := s.tr.Pods[podIndex]
	snapshot := s.dir.Snapshot()
	decision := replay.Decide("scored", snapshot.Cards, tracePod.Pod, s.gate, s.checker, scoringWeights)
	if !decision.Admitted {
		return false, 0
	}
	violations := 0
	card, ok := cardByID(snapshot.Cards, decision.Card.ID)
	if !ok || !s.gate.Check(tracePod.Pod, card).Admit || !s.checker.Check(tracePod.Pod, card).Admit {
		violations++
	}
	created := s.exec.Bind(tracePod.Pod, model.Placement{Node: decision.Card.Node, CardID: decision.Card.ID}, int64(tick))
	if created.ID == "" {
		s.startupFailures++
		return false, violations
	}
	if s.podStart[podIndex] != -1 {
		violations++
	}
	s.podStart[podIndex] = tick
	s.addActivePod(podIndex)
	if l, ok := s.exec.Leases.Get(created.ID); !ok || l.State != model.LeaseActive || l.StartMillis != int64(tick) {
		violations++
	}
	s.completions = append(s.completions, activePod{
		leaseID:  created.ID,
		podIndex: podIndex,
		endTick:  tick + tracePod.Duration,
	})
	cardViolations, negativeMeasured := validateCards(s.dir.Snapshot().Cards)
	violations += cardViolations
	if negativeMeasured {
		s.startupFailures++
	}
	return true, violations
}

func (s *runState) attemptGang(request request, tick int) (bool, int) {
	snapshot := s.dir.Snapshot()
	pods := make([]model.Pod, len(request.PodIndexes))
	for i, podIndex := range request.PodIndexes {
		pods[i] = s.tr.Pods[podIndex].Pod
	}
	placements, err := gang.PlanPlacements(gang.Request{Pods: pods, Cards: snapshot.Cards}, s.gate, s.checker)
	if err != nil {
		return false, 0
	}
	violations := 0
	for i, placement := range placements {
		card, ok := cardByID(snapshot.Cards, placement.CardID)
		if !ok || !s.gate.Check(pods[i], card).Admit || !s.checker.Check(pods[i], card).Admit {
			violations++
		}
	}
	beforeLive := liveLeaseCount(s.exec.Leases.List())
	beforeCards := append([]model.Card(nil), snapshot.Cards...)
	plan, err := gang.ReserveWithGate(s.exec, placements, pods, s.gate, s.checker, int64(tick))
	if err != nil {
		s.startupFailures++
		if liveLeaseCount(s.exec.Leases.List()) != beforeLive {
			violations++
		}
		if !cardsCapacityEqual(beforeCards, s.dir.Snapshot().Cards) {
			violations++
		}
		return false, violations
	}
	if len(plan.LeaseIDs) != len(pods) {
		violations++
		gang.Unreserve(s.exec, plan.LeaseIDs, int64(tick))
		s.startupFailures++
		return false, violations
	}
	if !gang.Activate(s.exec, plan.LeaseIDs, int64(tick)) {
		violations++
		gang.Unreserve(s.exec, plan.LeaseIDs, int64(tick))
		s.startupFailures++
		return false, violations
	}
	for i, leaseID := range plan.LeaseIDs {
		l, ok := s.exec.Leases.Get(leaseID)
		if !ok || l.State != model.LeaseActive || l.StartMillis != int64(tick) || l.Placement != placements[i] {
			violations++
		}
	}
	cardViolations, negativeMeasured := validateCards(s.dir.Snapshot().Cards)
	violations += cardViolations
	if negativeMeasured {
		s.startupFailures++
	}
	for i, podIndex := range request.PodIndexes {
		tracePod := s.tr.Pods[podIndex]
		if s.podStart[podIndex] != -1 {
			violations++
		}
		s.podStart[podIndex] = tick
		s.addActivePod(podIndex)
		s.completions = append(s.completions, activePod{
			leaseID:  plan.LeaseIDs[i],
			podIndex: podIndex,
			endTick:  tick + tracePod.Duration,
		})
	}
	return true, violations
}

func cardByID(cards []model.Card, cardID string) (model.Card, bool) {
	for _, card := range cards {
		if card.ID == cardID {
			return card, true
		}
	}
	return model.Card{}, false
}

func validateCards(cards []model.Card) (int, bool) {
	violations := 0
	negativeMeasured := false
	for _, card := range cards {
		if card.MeasuredFreeMiB < 0 || card.MeasuredUsedMiB < 0 || card.DeclaredFreeMiB < 0 {
			violations++
			negativeMeasured = true
		}
		if card.MeasuredFreeMiB > card.MemoryMiB || card.MeasuredUsedMiB > card.MemoryMiB ||
			card.DeclaredFreeMiB > card.MemoryMiB {
			violations++
		}
		if card.MeasuredFreeMiB+card.MeasuredUsedMiB != card.MemoryMiB {
			violations++
		}
		if card.UsedSlices < 0 || card.UsedSlices > card.SliceCount {
			violations++
		}
		if card.SensitiveUsedMiB < 0 || card.SensitiveUsedMiB > card.MeasuredUsedMiB {
			violations++
		}
	}
	return violations, negativeMeasured
}

func liveLeaseCount(leases []model.Lease) int {
	count := 0
	for _, l := range leases {
		if l.State == model.LeasePending || l.State == model.LeaseActive {
			count++
		}
	}
	return count
}

func cardsCapacityEqual(before, after []model.Card) bool {
	if len(before) != len(after) {
		return false
	}
	afterByID := make(map[string]model.Card, len(after))
	for _, card := range after {
		afterByID[card.ID] = card
	}
	for _, prior := range before {
		current, ok := afterByID[prior.ID]
		if !ok {
			return false
		}
		if prior.UsedSlices != current.UsedSlices ||
			prior.DeclaredFreeMiB != current.DeclaredFreeMiB ||
			prior.MeasuredFreeMiB != current.MeasuredFreeMiB ||
			prior.MeasuredUsedMiB != current.MeasuredUsedMiB ||
			prior.SensitiveUsedMiB != current.SensitiveUsedMiB {
			return false
		}
	}
	return true
}

func (s *runState) addActivePod(podIndex int) {
	tracePod := s.tr.Pods[podIndex]
	s.activeTenantMemory[tracePod.Pod.Tenant] += tracePod.Pod.MemoryMiB
}

func (s *runState) removeActivePod(podIndex int) {
	tracePod := s.tr.Pods[podIndex]
	remaining := s.activeTenantMemory[tracePod.Pod.Tenant] - tracePod.Pod.MemoryMiB
	if remaining <= 0 {
		delete(s.activeTenantMemory, tracePod.Pod.Tenant)
		return
	}
	s.activeTenantMemory[tracePod.Pod.Tenant] = remaining
}

func (s *runState) sampleActiveTenants() {
	total := int64(0)
	for _, memory := range s.activeTenantMemory {
		total += memory
	}
	if total <= 0 {
		return
	}
	maxDeviation := 0.0
	for _, tenant := range []string{"a", "b", "c"} {
		share := float64(s.activeTenantMemory[tenant]) * 100 / float64(total)
		deviation := math.Abs(share - tenantTargets[tenant])
		if deviation > maxDeviation {
			maxDeviation = deviation
		}
	}
	s.activeDeviationSum += maxDeviation
	s.activeTicks++
}

func (s *runState) summary() rawRow {
	started := 0
	completed := 0
	deadlineMisses := 0
	jct := make([]float64, 0, len(s.tr.Pods))
	waitAll := make([]float64, 0, len(s.tr.Pods))
	lowWaits := make([]float64, 0, len(s.tr.Pods))
	tenantStarted := make(map[string]int)
	lowPods := 0
	for podIndex, tracePod := range s.tr.Pods {
		if s.podStart[podIndex] >= 0 {
			started++
			tenantStarted[tracePod.Pod.Tenant]++
		}
		waitTicks := ticks - tracePod.Arrival
		if s.podStart[podIndex] >= 0 {
			waitTicks = s.podStart[podIndex] - tracePod.Arrival
		}
		waitAll = append(waitAll, float64(waitTicks))
		if tracePod.Pod.Priority == 0 {
			lowPods++
			lowWaits = append(lowWaits, float64(waitTicks))
		}
		if s.podComplete[podIndex] >= 0 {
			completed++
			jct = append(jct, float64(s.podComplete[podIndex]-tracePod.Arrival))
		}
		if tracePod.Pod.DeadlineMillis > 0 &&
			(s.podComplete[podIndex] < 0 || int64(s.podComplete[podIndex]) > tracePod.Pod.DeadlineMillis) {
			deadlineMisses++
		}
	}
	jctP50, jctP95 := percentiles(jct)
	maxWait := 0.0
	for _, wait := range waitAll {
		if wait > maxWait {
			maxWait = wait
		}
	}
	_, p95Wait := percentiles(waitAll)
	lowMaxWait := 0.0
	starved := 0
	for _, wait := range lowWaits {
		if wait > lowMaxWait {
			lowMaxWait = wait
		}
		if wait > float64(starvationThresholdTicks) {
			starved++
		}
	}
	tenantDeviation := 0.0
	if started > 0 {
		for _, tenant := range []string{"a", "b", "c"} {
			share := float64(tenantStarted[tenant]) * 100 / float64(started)
			deviation := math.Abs(share - tenantTargets[tenant])
			if deviation > tenantDeviation {
				tenantDeviation = deviation
			}
		}
	}
	activeTenantDeviation := 0.0
	if s.activeTicks > 0 {
		activeTenantDeviation = s.activeDeviationSum / float64(s.activeTicks)
	}
	return rawRow{
		requests:            len(s.tr.Requests),
		pods:                len(s.tr.Pods),
		started:             started,
		completed:           completed,
		startupFailures:     s.startupFailures,
		deadlineMisses:      deadlineMisses,
		jctP50:              jctP50,
		jctP95:              jctP95,
		maxWait:             int(math.Round(maxWait)),
		p95Wait:             int(math.Round(p95Wait)),
		holBlocked:          s.holBlocked,
		lowPriorityPods:     lowPods,
		lowPriorityMaxWait:  int(math.Round(lowMaxWait)),
		lowPriorityStarved:  starved,
		throughput:          float64(completed) / float64(ticks),
		tenantShareDevPP:    tenantDeviation,
		activeTenantDevPP:   activeTenantDeviation,
		invariantViolations: s.invariantViolations,
	}
}

func percentiles(values []float64) (float64, float64) {
	if len(values) == 0 {
		return 0, 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	at := func(q float64) float64 {
		index := int(math.Round(float64(len(sorted)-1) * q))
		if index < 0 {
			index = 0
		}
		if index >= len(sorted) {
			index = len(sorted) - 1
		}
		return sorted[index]
	}
	return at(0.5), at(0.95)
}

func writeCSV(path string, rows []rawRow) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	file, err := os.Create(path)
	if err != nil {
		return err
	}
	defer file.Close()
	writer := csv.NewWriter(file)
	if err := writer.Write(rawHeader); err != nil {
		return err
	}
	for _, row := range rows {
		record := []string{
			row.load,
			row.gangMix,
			row.priorityMix,
			row.arm,
			strconv.FormatInt(row.seed, 10),
			strconv.Itoa(row.requests),
			strconv.Itoa(row.pods),
			strconv.Itoa(row.started),
			strconv.Itoa(row.completed),
			strconv.Itoa(row.startupFailures),
			strconv.Itoa(row.deadlineMisses),
			formatMetric(row.jctP50),
			formatMetric(row.jctP95),
			strconv.Itoa(row.maxWait),
			strconv.Itoa(row.p95Wait),
			strconv.Itoa(row.holBlocked),
			strconv.Itoa(row.lowPriorityPods),
			strconv.Itoa(row.lowPriorityMaxWait),
			strconv.Itoa(row.lowPriorityStarved),
			formatMetric(row.throughput),
			formatMetric(row.tenantShareDevPP),
			formatMetric(row.activeTenantDevPP),
			strconv.Itoa(row.invariantViolations),
		}
		if err := writer.Write(record); err != nil {
			return err
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		return err
	}
	return file.Close()
}

func formatMetric(value float64) string {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return ""
	}
	return strconv.FormatFloat(value, 'f', 3, 64)
}
