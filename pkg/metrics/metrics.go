// Package metrics provides a small Prometheus text registry for the reference
// processes. It has no third-party dependency.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Labels is a metric label set.
type Labels map[string]string

// DefaultBuckets covers scheduler decisions, which usually finish in
// milliseconds.
var DefaultBuckets = []float64{0.001, 0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5}

type metricType string

const (
	counterType   metricType = "counter"
	gaugeType     metricType = "gauge"
	histogramType metricType = "histogram"
)

type histogram struct {
	buckets []float64
	counts  []uint64
	sum     float64
	count   uint64
}

// Registry is a thread-safe metric registry.
type Registry struct {
	mu         sync.Mutex
	types      map[string]metricType
	values     map[string]map[string]float64
	histograms map[string]map[string]*histogram
}

// New creates an empty registry.
func New() *Registry {
	return &Registry{
		types:      make(map[string]metricType),
		values:     make(map[string]map[string]float64),
		histograms: make(map[string]map[string]*histogram),
	}
}

// Add increments a counter. If the name was already registered with another
// type, the write is ignored so a scrape never sees a type change.
func (r *Registry) Add(name string, labels Labels, delta float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.types[name]; ok && existing != counterType {
		return
	}
	r.types[name] = counterType
	if r.values[name] == nil {
		r.values[name] = make(map[string]float64)
	}
	r.values[name][labelSet(labels)] += delta
}

// Set records a gauge value. A type conflict is ignored.
func (r *Registry) Set(name string, labels Labels, value float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.types[name]; ok && existing != gaugeType {
		return
	}
	r.types[name] = gaugeType
	if r.values[name] == nil {
		r.values[name] = make(map[string]float64)
	}
	r.values[name][labelSet(labels)] = value
}

// Observe records a histogram observation. A type conflict is ignored.
func (r *Registry) Observe(name string, labels Labels, value float64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.types[name]; ok && existing != histogramType {
		return
	}
	r.types[name] = histogramType
	if r.histograms[name] == nil {
		r.histograms[name] = make(map[string]*histogram)
	}
	key := labelSet(labels)
	h := r.histograms[name][key]
	if h == nil {
		h = &histogram{buckets: DefaultBuckets, counts: make([]uint64, len(DefaultBuckets))}
		r.histograms[name][key] = h
	}
	h.sum += value
	h.count++
	for i, bucket := range h.buckets {
		if value <= bucket {
			h.counts[i]++
		}
	}
}

// Series is one labeled value in a gauge family replacement.
type Series struct {
	Labels Labels
	Value  float64
}

// ReplaceGauge atomically replaces every series in a gauge family. It is the
// safe way to publish a per-card snapshot: a scrape sees the old family or the
// new family, never a partially deleted set. A type conflict is ignored.
func (r *Registry) ReplaceGauge(name string, series []Series) {
	values := make(map[string]float64, len(series))
	for _, item := range series {
		values[labelSet(item.Labels)] = item.Value
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.types[name]; ok && existing != gaugeType {
		return
	}
	r.types[name] = gaugeType
	r.values[name] = values
	delete(r.histograms, name)
}

// Delete removes a metric and all of its series. Use it to reset a gauge set
// between collection cycles.
func (r *Registry) Delete(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.types, name)
	delete(r.values, name)
	delete(r.histograms, name)
}

// WritePrometheus writes the registry in the Prometheus text format. The
// registry lock is released before the network write so a slow scraper cannot
// block scheduler metric updates.
func (r *Registry) WritePrometheus(w io.Writer) error {
	r.mu.Lock()
	data := r.renderLocked()
	r.mu.Unlock()
	_, err := io.WriteString(w, data)
	return err
}

func (r *Registry) renderLocked() string {
	names := make([]string, 0, len(r.types))
	for name := range r.types {
		names = append(names, name)
	}
	sort.Strings(names)

	var b strings.Builder
	for _, name := range names {
		fmt.Fprintf(&b, "# TYPE %s %s\n", name, r.types[name])
		switch r.types[name] {
		case histogramType:
			keys := sortedKeys(r.histograms[name])
			for _, key := range keys {
				h := r.histograms[name][key]
				for i, bucket := range h.buckets {
					fmt.Fprintf(&b, "%s_bucket%s %d\n", name, withLabel(key, "le", formatFloat(bucket)), h.counts[i])
				}
				fmt.Fprintf(&b, "%s_bucket%s %d\n", name, withLabel(key, "le", "+Inf"), h.count)
				fmt.Fprintf(&b, "%s_sum%s %s\n", name, key, formatFloat(h.sum))
				fmt.Fprintf(&b, "%s_count%s %d\n", name, key, h.count)
			}
		default:
			keys := sortedKeys(r.values[name])
			for _, key := range keys {
				fmt.Fprintf(&b, "%s%s %s\n", name, key, formatFloat(r.values[name][key]))
			}
		}
	}
	return b.String()
}

func labelSet(labels Labels) string {
	if len(labels) == 0 {
		return ""
	}
	keys := make([]string, 0, len(labels))
	for key := range labels {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	b.WriteByte('{')
	for i, key := range keys {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(key)
		b.WriteString(`="`)
		b.WriteString(escape(labels[key]))
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func withLabel(set, key, value string) string {
	if set == "" {
		return "{" + key + `="` + escape(value) + `"}`
	}
	return set[:len(set)-1] + "," + key + `="` + escape(value) + `"}`
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for key := range m {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func escape(value string) string {
	value = strings.ReplaceAll(value, `\`, `\\`)
	value = strings.ReplaceAll(value, `"`, `\"`)
	value = strings.ReplaceAll(value, "\n", `\n`)
	return value
}

func formatFloat(value float64) string {
	return strconv.FormatFloat(value, 'g', -1, 64)
}
