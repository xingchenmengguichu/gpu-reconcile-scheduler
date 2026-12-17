package ledger

import "math"

// staleItem is one active tenant in the non-cumulative (stale sample) mode.
// Its deficit is fixed for the whole round because the allocator reads the
// previous round's sample rather than updating counts per slot.
type staleItem struct {
	index   int
	deficit float64
}

// staleHeap is a deterministic max-heap ordered by deficit descending, then by
// tenant index ascending, matching the linear scan's strict-greater tie-break.
type staleHeap struct {
	items []staleItem
}

func (h *staleHeap) better(a, b staleItem) bool {
	if a.deficit != b.deficit {
		return a.deficit > b.deficit
	}
	return a.index < b.index
}

func (h *staleHeap) siftDown(root int) {
	for {
		best := root
		left := 2*root + 1
		right := left + 1
		if left < len(h.items) && h.better(h.items[left], h.items[best]) {
			best = left
		}
		if right < len(h.items) && h.better(h.items[right], h.items[best]) {
			best = right
		}
		if best == root {
			return
		}
		h.items[root], h.items[best] = h.items[best], h.items[root]
		root = best
	}
}

func (h *staleHeap) popMax() staleItem {
	top := h.items[0]
	last := len(h.items) - 1
	h.items[0] = h.items[last]
	h.items = h.items[:last]
	if len(h.items) > 0 {
		h.siftDown(0)
	}
	return top
}

// cumulativeDeficit computes target - 100*count/total using the same
// operation order as the reference scan so ties and rounding match exactly.
func cumulativeDeficit(target float64, count, total int) float64 {
	share := 0.0
	if total > 0 {
		share = float64(count) * 100 / float64(total)
	}
	return target - share
}

// cumulativeTargetEligible reports whether a target can ever win a selection.
// NaN and -Inf never satisfy deficit > -Inf (the scan's initial best), while
// finite targets and +Inf do. A float64 count conversion in the fast path is
// exact because the queue is only used for bounded total counts.
func cumulativeTargetEligible(target float64) bool {
	return !math.IsNaN(target) && !math.IsInf(target, -1)
}

// allocateStale implements the non-cumulative mode with a max-heap. Because
// the sample-based deficit is constant during the round, the heap top keeps
// winning until its demand is exhausted, so demand can be served in one batch
// per tenant instead of one rescan per slot.
func (l *Ledger) allocateStale(demand []int, slots int, round []int) {
	remaining := append([]int(nil), demand...)
	h := staleHeap{items: make([]staleItem, 0, len(demand))}
	count := l.sampleCount
	for i := range remaining {
		if remaining[i] <= 0 {
			continue
		}
		share := 0.0
		if count > 0 {
			share = float64(l.sample[i]) * 100 / float64(count)
		}
		deficit := l.targets[i] - share
		if deficit > math.Inf(-1) {
			h.items = append(h.items, staleItem{index: i, deficit: deficit})
		}
	}
	for i := len(h.items)/2 - 1; i >= 0; i-- {
		h.siftDown(i)
	}
	left := slots
	for left > 0 && len(h.items) > 0 {
		item := h.popMax()
		i := item.index
		take := remaining[i]
		if take > left {
			take = left
		}
		remaining[i] -= take
		round[i] += take
		l.totals[i] += take
		l.totalCount += take
		left -= take
	}
}

// cumulativeQueue is a deterministic tournament priority queue over the
// cumulative-mode deficits. A node stores the winning tenant at the current
// total count N and the next integer N at which that winner could change.
// Only the selected tenant's count changes per slot, so updating its leaf can
// repair the path in O(log T); time-triggered events repair nodes lazily.
type cumulativeQueue struct {
	targets []float64
	counts  []int
	size    int
	winners []int
	events  []int
	maxN    int
}

func newCumulativeQueue(targets []float64, counts []int, remaining []int, totalCount, maxN int) *cumulativeQueue {
	size := 1
	for size < len(targets) {
		size <<= 1
	}
	sentinel := maxN + 1
	winners := make([]int, 2*size)
	events := make([]int, 2*size)
	for i := range winners {
		winners[i] = -1
	}
	for i := range events {
		events[i] = sentinel
	}
	for i, pending := range remaining {
		if pending > 0 {
			winners[size+i] = i
		}
	}
	q := &cumulativeQueue{
		targets: targets,
		counts:  counts,
		size:    size,
		winners: winners,
		events:  events,
		maxN:    maxN,
	}
	for node := size - 1; node >= 1; node-- {
		q.recompute(node, totalCount)
	}
	return q
}

func (q *cumulativeQueue) pick(a, b, total int) int {
	if a < 0 {
		return b
	}
	if b < 0 {
		return a
	}
	da := cumulativeDeficit(q.targets[a], q.counts[a], total)
	db := cumulativeDeficit(q.targets[b], q.counts[b], total)
	ea := da > math.Inf(-1)
	eb := db > math.Inf(-1)
	if ea != eb {
		if ea {
			return a
		}
		return b
	}
	if !ea {
		return -1
	}
	if da != db {
		if da > db {
			return a
		}
		return b
	}
	if a < b {
		return a
	}
	return b
}

func (q *cumulativeQueue) better(i, j, total int) bool {
	if i < 0 {
		return false
	}
	if j < 0 {
		return true
	}
	di := cumulativeDeficit(q.targets[i], q.counts[i], total)
	dj := cumulativeDeficit(q.targets[j], q.counts[j], total)
	ei := di > math.Inf(-1)
	ej := dj > math.Inf(-1)
	if ei != ej {
		return ei
	}
	if !ei {
		return false
	}
	if di != dj {
		return di > dj
	}
	return i < j
}

// crossTime returns the first integer total count after total at which loser
// becomes strictly better than winner, given fixed counts and targets, or
// maxN+1 when no crossing occurs during the round. Pair order can only move
// from winner to loser as total grows when the loser has more cumulative
// allocations; the analytic threshold is verified against the exact
// comparator and falls back to binary search if rounding moves the boundary.
func (q *cumulativeQueue) crossTime(loser, winner, total int) int {
	sentinel := q.maxN + 1
	if loser < 0 || winner < 0 || total >= q.maxN {
		return sentinel
	}
	if !cumulativeTargetEligible(q.targets[loser]) || !cumulativeTargetEligible(q.targets[winner]) {
		return sentinel
	}
	tl, tw := q.counts[loser], q.counts[winner]
	b := float64(tl)*100 - float64(tw)*100
	if !(b > 0) {
		return sentinel
	}
	a := q.targets[loser] - q.targets[winner]
	if !(a > 0) {
		if !q.better(loser, winner, q.maxN) {
			return sentinel
		}
	}
	lo := total + 1
	c := q.maxN
	if a > 0 {
		threshold := b / a
		if !math.IsInf(threshold, 0) && !math.IsNaN(threshold) {
			floored := math.Floor(threshold)
			switch {
			case floored < float64(lo):
				c = lo
			case floored > float64(q.maxN):
				c = q.maxN
			default:
				c = int(floored)
			}
		}
	}
	if c < lo {
		c = lo
	}
	if q.better(loser, winner, c) {
		if c == lo || !q.better(loser, winner, c-1) {
			return c
		}
		left, right := lo, c-1
		for left < right {
			mid := left + (right-left)/2
			if q.better(loser, winner, mid) {
				right = mid
			} else {
				left = mid + 1
			}
		}
		return left
	}
	if c >= q.maxN {
		return sentinel
	}
	if q.better(loser, winner, c+1) {
		return c + 1
	}
	if c+1 >= q.maxN {
		return sentinel
	}
	if !q.better(loser, winner, q.maxN) {
		return sentinel
	}
	left, right := c+2, q.maxN
	for left < right {
		mid := left + (right-left)/2
		if q.better(loser, winner, mid) {
			right = mid
		} else {
			left = mid + 1
		}
	}
	return left
}

func (q *cumulativeQueue) recompute(node, total int) {
	left := node * 2
	right := left + 1
	wl, wr := q.winners[left], q.winners[right]
	w := q.pick(wl, wr, total)
	q.winners[node] = w
	event := q.events[left]
	if q.events[right] < event {
		event = q.events[right]
	}
	if w >= 0 && wl >= 0 && wr >= 0 {
		loser := wr
		if w == wr {
			loser = wl
		}
		if loser != w {
			if crossing := q.crossTime(loser, w, total); crossing < event {
				event = crossing
			}
		}
	}
	q.events[node] = event
}

func (q *cumulativeQueue) refresh(node, total int) {
	if q.events[node] > total || node >= q.size {
		return
	}
	q.refresh(node*2, total)
	q.refresh(node*2+1, total)
	q.recompute(node, total)
}

func (q *cumulativeQueue) setLeaf(index int, active bool, total int) {
	leaf := q.size + index
	if active {
		q.winners[leaf] = index
	} else {
		q.winners[leaf] = -1
	}
	q.events[leaf] = q.maxN + 1
	for node := leaf / 2; node >= 1; node /= 2 {
		q.refresh(node*2, total)
		q.refresh(node*2+1, total)
		q.recompute(node, total)
	}
}

func (q *cumulativeQueue) winner() int {
	return q.winners[1]
}

// cumulativeQueueSafe limits the priority-queue path to counts and target
// magnitudes where the analytic crossing threshold is far from float64
// rounding boundaries. Pathological inputs fall back to the exact scan.
func (l *Ledger) cumulativeQueueSafe(slots int) bool {
	const (
		floatEpsilon = 2.220446049250313e-16 // 2^-52
		maxFastN     = int64(1) << 40
	)
	maxAbs := 0.0
	for _, target := range l.targets {
		if math.IsNaN(target) || math.IsInf(target, 0) {
			return false
		}
		if abs := math.Abs(target); abs > maxAbs {
			maxAbs = abs
		}
	}
	if l.totalCount < 0 || slots > int(^uint(0)>>1)-l.totalCount {
		return false
	}
	maxN := l.totalCount + slots
	if int64(maxN) > maxFastN {
		return false
	}
	if maxN <= 1 {
		return true
	}
	maxTotal := 0
	for _, count := range l.totals {
		if count > maxTotal {
			maxTotal = count
		}
	}
	if maxTotal < 0 {
		return false
	}
	maxShare := 100 * (float64(maxTotal) + float64(slots)) / float64(maxN)
	n := float64(maxN)
	minStep := 100 / (n * (n + 1))
	tolerance := 16 * floatEpsilon * (maxAbs + maxShare + 1)
	return minStep > tolerance
}

// canUseEqualQueue reports whether every target is the same finite share and
// counts stay in the range where float64(t)*100 and int-to-float conversion are
// exact. In that case the largest-deficit rule reduces to the tenant with the
// smallest running total, which a min-heap tracks without float division.
func (l *Ledger) canUseEqualQueue(slots int) bool {
	const (
		floatEpsilon = 2.220446049250313e-16 // 2^-52
		maxFastN     = int64(1) << 40
	)
	if len(l.targets) == 0 {
		return false
	}
	first := l.targets[0]
	if math.IsNaN(first) || math.IsInf(first, 0) {
		return false
	}
	for _, target := range l.targets[1:] {
		if target != first {
			return false
		}
	}
	if l.totalCount < 0 || slots > int(^uint(0)>>1)-l.totalCount {
		return false
	}
	maxN := l.totalCount + slots
	if int64(maxN) > maxFastN {
		return false
	}
	if maxN > 1 {
		minShareStep := 100 / float64(maxN)
		tolerance := 16 * floatEpsilon * (math.Abs(first) + 101)
		if minShareStep <= tolerance {
			return false
		}
	}
	return true
}

// equalItem is one active tenant in the equal-target min-heap.
type equalItem struct {
	index int
	count int
}

// equalHeap is a deterministic min-heap ordered by count ascending, then by
// tenant index ascending, matching the strict-greater scan tie-break.
type equalHeap struct {
	items []equalItem
}

func (h *equalHeap) better(a, b equalItem) bool {
	if a.count != b.count {
		return a.count < b.count
	}
	return a.index < b.index
}

func (h *equalHeap) siftDown(root int) {
	for {
		best := root
		left := 2*root + 1
		right := left + 1
		if left < len(h.items) && h.better(h.items[left], h.items[best]) {
			best = left
		}
		if right < len(h.items) && h.better(h.items[right], h.items[best]) {
			best = right
		}
		if best == root {
			return
		}
		h.items[root], h.items[best] = h.items[best], h.items[root]
		root = best
	}
}

func (h *equalHeap) siftUp(child int) {
	for child > 0 {
		parent := (child - 1) / 2
		if !h.better(h.items[child], h.items[parent]) {
			return
		}
		h.items[child], h.items[parent] = h.items[parent], h.items[child]
		child = parent
	}
}

func (h *equalHeap) popMin() equalItem {
	top := h.items[0]
	last := len(h.items) - 1
	h.items[0] = h.items[last]
	h.items = h.items[:last]
	if len(h.items) > 0 {
		h.siftDown(0)
	}
	return top
}

func (h *equalHeap) push(item equalItem) {
	h.items = append(h.items, item)
	h.siftUp(len(h.items) - 1)
}

func (l *Ledger) allocateCumulativeEqual(remaining []int, slots int, round []int) {
	h := equalHeap{items: make([]equalItem, 0, len(remaining))}
	for i, pending := range remaining {
		if pending > 0 {
			h.items = append(h.items, equalItem{index: i, count: l.totals[i]})
		}
	}
	for i := len(h.items)/2 - 1; i >= 0; i-- {
		h.siftDown(i)
	}
	left := slots
	for left > 0 && len(h.items) > 0 {
		item := h.popMin()
		i := item.index
		remaining[i]--
		round[i]++
		l.totals[i]++
		l.totalCount++
		left--
		if remaining[i] > 0 {
			h.push(equalItem{index: i, count: l.totals[i]})
		}
	}
}

// allocateCumulativeScan is the exact O(KT) fallback for unusual targets or
// huge counts where float rounding could invalidate an analytic certificate.
func (l *Ledger) allocateCumulativeScan(remaining []int, slots int, round []int) {
	for s := 0; s < slots; s++ {
		best := -1
		bestDeficit := math.Inf(-1)
		for i := range remaining {
			if remaining[i] <= 0 {
				continue
			}
			deficit := cumulativeDeficit(l.targets[i], l.totals[i], l.totalCount)
			if deficit > bestDeficit {
				bestDeficit = deficit
				best = i
			}
		}
		if best < 0 {
			break
		}
		remaining[best]--
		round[best]++
		l.totals[best]++
		l.totalCount++
	}
}

// allocateCumulative implements the cumulative mode. The first slot starts at
// totalCount == 0 where all shares are zero; later slots use the tournament
// queue, with an exact scan fallback outside the queue's safe numeric domain.
func (l *Ledger) allocateCumulative(demand []int, slots int, round []int) {
	remaining := append([]int(nil), demand...)
	if l.canUseEqualQueue(slots) {
		l.allocateCumulativeEqual(remaining, slots, round)
		return
	}
	if !l.cumulativeQueueSafe(slots) {
		l.allocateCumulativeScan(remaining, slots, round)
		return
	}
	left := slots
	if l.totalCount == 0 {
		best := -1
		bestDeficit := math.Inf(-1)
		for i := range remaining {
			if remaining[i] <= 0 {
				continue
			}
			if deficit := l.targets[i]; deficit > bestDeficit {
				bestDeficit = deficit
				best = i
			}
		}
		if best < 0 {
			return
		}
		remaining[best]--
		round[best]++
		l.totals[best]++
		l.totalCount++
		left--
	}
	if left <= 0 || len(l.targets) == 0 {
		return
	}
	active := false
	for _, pending := range remaining {
		if pending > 0 {
			active = true
			break
		}
	}
	if !active {
		return
	}
	maxN := l.totalCount + left
	q := newCumulativeQueue(l.targets, l.totals, remaining, l.totalCount, maxN)
	for left > 0 {
		best := q.winner()
		if best < 0 {
			break
		}
		remaining[best]--
		round[best]++
		l.totals[best]++
		l.totalCount++
		left--
		q.setLeaf(best, remaining[best] > 0, l.totalCount)
	}
}
