//go:build k8s

package kubescheduler

import (
	"testing"

	"k8s.io/kube-scheduler/framework"
)

func TestPluginImplementsFrameworkInterfaces(t *testing.T) {
	plugin := New(512)
	var _ framework.FilterPlugin = plugin
	var _ framework.ScorePlugin = plugin
	var _ framework.ScoreExtensions = plugin
	if plugin.Name() != PluginName {
		t.Fatalf("Name() = %q, want %q", plugin.Name(), PluginName)
	}
}
