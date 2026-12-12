package main

import (
	"reflect"
	"strings"
	"testing"

	"github.com/xingchenmengguichu/gpu-reconcile-scheduler/pkg/model"
)

func TestPlan(t *testing.T) {
	cards := []model.Card{
		{ID: "card-1", Node: "node-0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
	}
	original := append([]model.Card(nil), cards...)
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 2048},
		{ID: "pod-1", Slices: 1, MemoryMiB: 2048},
		{ID: "pod-2", Slices: 1, MemoryMiB: 2048},
	}
	placements, err := plan(cards, pods)
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Placement{
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-0"},
		{Node: "node-0", CardID: "card-1"},
	}
	if !reflect.DeepEqual(placements, want) {
		t.Fatalf("placements = %+v, want %+v", placements, want)
	}
	if !reflect.DeepEqual(cards, original) {
		t.Fatalf("input cards were mutated: %+v", cards)
	}
}

func TestPlanUsesDeclaredCapacity(t *testing.T) {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 2, MemoryMiB: 8192, DeclaredFreeMiB: 8192, MeasuredFreeMiB: 0},
	}
	pods := []model.Pod{{ID: "pod-0", Slices: 1, MemoryMiB: 4096}}
	placements, err := plan(cards, pods)
	if err != nil {
		t.Fatal(err)
	}
	if len(placements) != 1 || placements[0].CardID != "card-0" {
		t.Fatalf("placements = %+v", placements)
	}
}

func TestPlanUnschedulable(t *testing.T) {
	cards := []model.Card{
		{ID: "card-0", Node: "node-0", SliceCount: 1, MemoryMiB: 8192, DeclaredFreeMiB: 8192},
	}
	pods := []model.Pod{
		{ID: "pod-0", Slices: 1, MemoryMiB: 1024},
		{ID: "pod-1", Slices: 1, MemoryMiB: 1024},
	}
	_, err := plan(cards, pods)
	if err == nil {
		t.Fatal("expected an unschedulable error")
	}
	if !strings.Contains(err.Error(), "pod-1") {
		t.Fatalf("error does not name the pod: %v", err)
	}
}
