package dashboards

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// TestShippedMetricsMatchDocs extracts every metric name registered by the
// shipped Go packages and checks that docs/operations/metrics.md documents it.
// A metric renamed in code without updating the contract fails here.
func TestShippedMetricsMatchDocs(t *testing.T) {
	root := filepath.Join("..", "..")
	shipped := shippedMetricNames(t, root)
	if len(shipped) < 20 {
		t.Fatalf("only %d shipped metrics found; the AST scan probably missed the registries", len(shipped))
	}
	docsData, err := os.ReadFile(filepath.Join(root, "docs", "operations", "metrics.md"))
	if err != nil {
		t.Fatal(err)
	}
	documented := map[string]bool{}
	for _, match := range regexp.MustCompile("`([a-z][a-z0-9_]*)`").FindAllStringSubmatch(string(docsData), -1) {
		documented[match[1]] = true
	}
	for name := range shipped {
		if strings.HasSuffix(name, "_bucket") || strings.HasSuffix(name, "_sum") || strings.HasSuffix(name, "_count") {
			continue
		}
		if !documented[name] {
			t.Errorf("shipped metric %q is missing from docs/operations/metrics.md", name)
		}
	}
	for name := range metricLabels {
		if name == "up" || strings.HasPrefix(name, "scheduler:") {
			continue
		}
		base := name
		for _, suffix := range []string{"_bucket", "_sum", "_count"} {
			if strings.HasSuffix(name, suffix) {
				base = strings.TrimSuffix(name, suffix)
				break
			}
		}
		if !shipped[base] {
			t.Errorf("dashboard metric %q has no shipped registry publisher", name)
		}
		if !documented[name] && !documented[base] {
			t.Errorf("dashboard metric %q is missing from docs/operations/metrics.md", name)
		}
	}
}

func shippedMetricNames(t *testing.T, root string) map[string]bool {
	t.Helper()
	shipped := make(map[string]bool)
	nameRe := regexp.MustCompile(`^[a-z][a-z0-9_]*$`)
	for _, dir := range []string{"pkg", "internal", "cmd"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, entry os.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return nil
			}
			file, parseErr := parser.ParseFile(token.NewFileSet(), path, nil, 0)
			if parseErr != nil {
				return parseErr
			}
			ast.Inspect(file, func(node ast.Node) bool {
				call, ok := node.(*ast.CallExpr)
				if !ok || len(call.Args) == 0 {
					return true
				}
				selector, ok := call.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				method := selector.Sel.Name
				if method != "Add" && method != "Set" && method != "Observe" && method != "ReplaceGauge" {
					return true
				}
				literal, ok := call.Args[0].(*ast.BasicLit)
				if !ok || literal.Kind != token.STRING {
					return true
				}
				name, unquoteErr := strconv.Unquote(literal.Value)
				if unquoteErr != nil || !nameRe.MatchString(name) {
					return true
				}
				shipped[name] = true
				if method == "Observe" {
					shipped[name+"_bucket"] = true
					shipped[name+"_sum"] = true
					shipped[name+"_count"] = true
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatalf("walk %s: %v", dir, err)
		}
	}
	return shipped
}

// TestRulesAndDashboardsReferenceShippedMetrics checks that every metric
// selector in the Prometheus rules and Grafana dashboards resolves to a
// documented metric, a recording rule, or the Prometheus built-in `up`.
func TestRulesAndDashboardsReferenceShippedMetrics(t *testing.T) {
	root := filepath.Join("..", "..")
	shipped := shippedMetricNames(t, root)
	recorded := map[string]bool{}
	type exprRef struct {
		source string
		expr   string
	}
	var expressions []exprRef
	for _, name := range []string{"rules.yaml", "rules-core.yaml", "recording.yaml"} {
		path := filepath.Join(root, "deploy", "prometheus", name)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		records, exprs := yamlMetricExpressions(string(data))
		for _, record := range records {
			recorded[record] = true
		}
		for _, expr := range exprs {
			expressions = append(expressions, exprRef{source: name, expr: expr})
		}
	}
	for _, path := range mustGlob(t, filepath.Join(root, "deploy", "dashboards", "*.json")) {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		var d dashboard
		if err := json.Unmarshal(data, &d); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, p := range d.Panels {
			for _, target := range p.Targets {
				if target.Expr != "" {
					expressions = append(expressions, exprRef{source: filepath.Base(path), expr: target.Expr})
				}
			}
		}
	}
	skipLabels := map[string]bool{"job": true, "instance": true, "le": true, "namespace": true, "pod": true, "endpoint": true}
	for _, labels := range metricLabels {
		for label := range labels {
			skipLabels[label] = true
		}
	}
	skipWords := promQLWords()
	problems := 0
	for _, ref := range expressions {
		for _, token := range metricTokens(ref.expr) {
			if skipWords[token] || skipLabels[token] || strings.HasPrefix(token, "_") {
				continue
			}
			if token == "up" || recorded[token] || metricLabels[token] != nil || shipped[token] {
				continue
			}
			t.Errorf("%s: metric %q has no shipped registry or recording rule in: %s", ref.source, token, ref.expr)
			problems++
		}
	}
	if problems > 0 {
		t.Logf("recorded rules: %v", sortedKeys(recorded))
	}
}

var (
	metricTokenRe = regexp.MustCompile(`\b[a-zA-Z_][a-zA-Z0-9_:]*\b`)
	varRefRe      = regexp.MustCompile(`\$[A-Za-z_][A-Za-z0-9_]*|\$\{[^}]*\}`)
)

func metricTokens(expression string) []string {
	var cleaned strings.Builder
	inQuote, escaped := false, false
	for _, r := range expression {
		if inQuote {
			if escaped {
				escaped = false
				continue
			}
			if r == '\\' {
				escaped = true
				continue
			}
			if r == '"' {
				inQuote = false
				cleaned.WriteByte(' ')
			}
			continue
		}
		if r == '"' {
			inQuote = true
			continue
		}
		cleaned.WriteRune(r)
	}
	text := varRefRe.ReplaceAllString(cleaned.String(), " ")
	return metricTokenRe.FindAllString(text, -1)
}

// TestHelmPrometheusRuleIncludesRecordingRules keeps the chart-only
// PrometheusRule in sync with the recording rules queried by the shipped
// dashboards.
func TestHelmPrometheusRuleIncludesRecordingRules(t *testing.T) {
	root := filepath.Join("..", "..")
	recordingData, err := os.ReadFile(filepath.Join(root, "deploy", "prometheus", "recording.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	templateData, err := os.ReadFile(filepath.Join(root, "deploy", "helm", "gpu-reconcile-scheduler", "templates", "prometheusrule.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	records, _ := yamlMetricExpressions(string(recordingData))
	if len(records) == 0 {
		t.Fatal("recording.yaml defines no recording rules")
	}
	for _, record := range records {
		if !strings.Contains(string(templateData), "record: "+record) {
			t.Errorf("Helm PrometheusRule is missing recording rule %q", record)
		}
	}
}

func yamlMetricExpressions(text string) (records, expressions []string) {
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); i++ {
		line := lines[i]
		trimmed := strings.TrimSpace(line)
		for _, prefix := range []string{"- record:", "record:"} {
			if strings.HasPrefix(trimmed, prefix) {
				records = append(records, strings.TrimSpace(strings.TrimPrefix(trimmed, prefix)))
				break
			}
		}
		if !strings.HasPrefix(trimmed, "expr:") {
			continue
		}
		indent := len(line) - len(strings.TrimLeft(line, " "))
		rest := strings.TrimSpace(strings.TrimPrefix(trimmed, "expr:"))
		if rest != ">-" && rest != "|" && rest != "|-" && rest != "|+" {
			expressions = append(expressions, rest)
			continue
		}
		var parts []string
		for j := i + 1; j < len(lines); j++ {
			next := lines[j]
			if strings.TrimSpace(next) == "" {
				continue
			}
			nextIndent := len(next) - len(strings.TrimLeft(next, " "))
			if nextIndent <= indent {
				break
			}
			parts = append(parts, strings.TrimSpace(next))
			i = j
		}
		expressions = append(expressions, strings.Join(parts, " "))
	}
	return records, expressions
}

func promQLWords() map[string]bool {
	words := []string{
		"sum", "min", "max", "avg", "count", "rate", "irate", "increase", "delta", "idelta",
		"deriv", "predict_linear", "resets", "changes", "histogram_quantile", "clamp_min",
		"clamp_max", "clamp", "vector", "scalar", "time", "abs", "ceil", "floor", "round",
		"topk", "bottomk", "quantile", "stddev", "stdvar", "count_values", "sort", "sort_desc",
		"label_replace", "label_join", "absent", "absent_over_time", "and", "or", "unless",
		"by", "without", "on", "ignoring", "group_left", "group_right", "bool", "offset",
		"avg_over_time", "max_over_time", "min_over_time", "sum_over_time", "count_over_time",
		"rate_over_time", "last_over_time", "present_over_time", "stddev_over_time",
		"start", "end", "atan2", "exp", "ln", "log2", "log10", "sqrt", "sgn", "deg", "rad",
	}
	out := make(map[string]bool, len(words))
	for _, word := range words {
		out[word] = true
	}
	return out
}

func mustGlob(t *testing.T, pattern string) []string {
	t.Helper()
	paths, err := filepath.Glob(pattern)
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 {
		t.Fatalf("no files match %s", pattern)
	}
	return paths
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for key := range m {
		out = append(out, key)
	}
	sort.Strings(out)
	return out
}
