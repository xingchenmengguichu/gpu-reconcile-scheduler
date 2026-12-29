package main

import "fmt"

const (
	maximumStates      = 200000
	maximumTransitions = 4000000
	maximumSearchDepth = 48
)

type searchLimits struct {
	MaximumStates      int
	MaximumTransitions int
	MaximumSearchDepth int
}

var defaultSearchLimits = searchLimits{
	MaximumStates:      maximumStates,
	MaximumTransitions: maximumTransitions,
	MaximumSearchDepth: maximumSearchDepth,
}

type explorationNode[State comparable] struct {
	state State
	depth int
}

// explore performs deterministic breadth-first exploration with fail-closed
// state, transition, and depth guards. Counters must be deterministic and
// independent of map iteration; enumerate returns actions in a fixed order.
func explore[State comparable, Action any](
	start State,
	enumerate func(State) []Action,
	apply func(State, Action) (State, bool, violationDelta),
	limits searchLimits,
	result *Result,
) error {
	if limits.MaximumStates <= 0 || limits.MaximumTransitions <= 0 || limits.MaximumSearchDepth <= 0 {
		return fmt.Errorf("invalid search limits: %+v", limits)
	}
	if result == nil {
		return fmt.Errorf("result is required")
	}
	queue := []explorationNode[State]{{state: start, depth: 0}}
	visited := map[State]struct{}{start: {}}

	for head := 0; head < len(queue); head++ {
		current := queue[head]
		if current.depth > result.MaxDepth {
			result.MaxDepth = current.depth
		}
		for _, action := range enumerate(current.state) {
			next, applied, delta := apply(current.state, action)
			if !applied {
				continue
			}
			result.Transitions++
			if result.Transitions > limits.MaximumTransitions {
				return fmt.Errorf("transition cap %d exceeded", limits.MaximumTransitions)
			}
			result.addDelta(delta)
			if _, seen := visited[next]; seen {
				continue
			}
			if len(visited) >= limits.MaximumStates {
				return fmt.Errorf("state cap %d exceeded", limits.MaximumStates)
			}
			nextDepth := current.depth + 1
			if nextDepth > limits.MaximumSearchDepth {
				return fmt.Errorf("search depth cap %d exceeded", limits.MaximumSearchDepth)
			}
			visited[next] = struct{}{}
			queue = append(queue, explorationNode[State]{state: next, depth: nextDepth})
		}
	}
	result.ReachableStates = len(visited)
	return nil
}
