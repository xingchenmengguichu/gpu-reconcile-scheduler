// Package contract asserts that the stage implementations satisfy the
// interfaces defined in pkg/model.
package contract

import (
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/directory"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/evaluate"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/execute"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/feasibility"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/lease"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/reconcile"
	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/scoring"
)

var (
	_ model.Directory    = (*directory.Directory)(nil)
	_ model.Reconciler   = reconcile.Gate{}
	_ model.Feasibility  = feasibility.Checker{}
	_ model.Scorer       = scoring.Scorer{}
	_ model.Executor     = (*execute.Executor)(nil)
	_ model.LeaseManager = (*lease.Manager)(nil)
	_ model.Evaluator    = (*evaluate.Recorder)(nil)
)
