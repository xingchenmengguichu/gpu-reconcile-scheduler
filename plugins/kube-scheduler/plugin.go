//go:build k8s

// Package kubescheduler is the kube-scheduler framework adapter.
//
// The build tag keeps the core module dependency-free. Run `go mod tidy`
// with network access, then `go build -tags k8s ./...`.
package kubescheduler

import (
	"context"

	v1 "k8s.io/api/core/v1"
	"k8s.io/kube-scheduler/framework"
)

// PluginName is the framework plugin name.
const PluginName = "GpuReconcileScheduler"

// Plugin implements FilterPlugin and ScorePlugin.
type Plugin struct {
	marginMiB int64
}

// New creates a plugin with the reconciliation margin.
func New(marginMiB int64) *Plugin {
	return &Plugin{marginMiB: marginMiB}
}

// Name returns the plugin name.
func (p *Plugin) Name() string { return PluginName }

// Filter rejects nodes whose measured free memory cannot satisfy the pod.
func (p *Plugin) Filter(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeInfo framework.NodeInfo) *framework.Status {
	_ = ctx
	_ = state
	_ = pod
	_ = nodeInfo
	// TODO: convert NodeInfo cards, apply reconcile.Gate and feasibility.Checker.
	return framework.NewStatus(framework.Success)
}

// Score ranks a node.
func (p *Plugin) Score(ctx context.Context, state framework.CycleState, pod *v1.Pod, nodeInfo framework.NodeInfo) (int64, *framework.Status) {
	_ = ctx
	_ = state
	_ = pod
	_ = nodeInfo
	// TODO: convert the node's cards, apply scoring.Scorer, return the best card score.
	return 0, framework.NewStatus(framework.Success)
}

// ScoreExtensions returns the normalizer.
func (p *Plugin) ScoreExtensions() framework.ScoreExtensions { return p }

// NormalizeScore normalizes scores to 0..100.
func (p *Plugin) NormalizeScore(ctx context.Context, state framework.CycleState, pod *v1.Pod, scores framework.NodeScoreList) *framework.Status {
	_ = ctx
	_ = state
	_ = pod
	_ = scores
	// TODO: normalize with the same rule as the extender.
	return framework.NewStatus(framework.Success)
}
