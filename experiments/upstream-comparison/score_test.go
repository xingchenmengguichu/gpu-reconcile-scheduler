package upstreamcomparison

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"testing"
)

func TestScoreLogFixture(t *testing.T) {
	metrics, err := ScoreLogFile("testdata/sample-log.csv")
	if err != nil {
		t.Fatalf("ScoreLogFile: %v", err)
	}
	want := ScoreMetrics{
		PlacementRate:      0.8,
		StartupFailures:    1,
		Completion:         3,
		DeadlineMisses:     2,
		P95DecisionLatency: 100,
		IdleOccupancy:      4,
	}
	if metrics != want {
		t.Fatalf("metrics = %+v, want %+v", metrics, want)
	}
	data, err := MarshalScore(metrics)
	if err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("score JSON: %v\n%s", err, data)
	}
	for _, key := range []string{
		"placementRate", "startupFailures", "completion",
		"deadlineMisses", "p95DecisionLatency", "idleOccupancy",
	} {
		if _, ok := decoded[key]; !ok {
			t.Errorf("score JSON is missing %q", key)
		}
	}
	if !strings.HasSuffix(string(data), "\n") {
		t.Error("score JSON does not end with a newline")
	}
}

func TestScoreLogRejectsInvalidLogs(t *testing.T) {
	cases := []struct {
		name       string
		log        string
		wantSubstr string
	}{
		{
			name:       "empty",
			log:        "",
			wantSubstr: "empty log",
		},
		{
			name:       "bad header",
			log:        "timestamp,event,pod_id,latency_ms,idle_ms\n0,offered,p1,,\n",
			wantSubstr: "header must be",
		},
		{
			name:       "wrong column count",
			log:        scoreHeader + "\n0,offered,p1,\n",
			wantSubstr: "expected 5 columns",
		},
		{
			name:       "unknown event",
			log:        scoreHeader + "\n0,other,p1,,\n",
			wantSubstr: "unknown event",
		},
		{
			name:       "negative timestamp",
			log:        scoreHeader + "\n-1,offered,p1,,\n",
			wantSubstr: "timestamp_ms must be >= 0",
		},
		{
			name:       "non-integer timestamp",
			log:        scoreHeader + "\nsoon,offered,p1,,\n",
			wantSubstr: "not an integer",
		},
		{
			name:       "timestamp goes backwards",
			log:        scoreHeader + "\n10,offered,p1,,\n9,bound,p1,,\n10,decision,,1,\n",
			wantSubstr: "went backwards",
		},
		{
			name:       "offered missing pod",
			log:        scoreHeader + "\n0,offered,,,\n1,decision,,5,\n",
			wantSubstr: "requires pod_id",
		},
		{
			name:       "decision missing latency",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,decision,,,\n",
			wantSubstr: "latency_ms is required",
		},
		{
			name:       "decision with pod id",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,decision,p1,5,\n",
			wantSubstr: "empty pod_id and idle_ms",
		},
		{
			name:       "decision with idle value",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,decision,,5,10\n",
			wantSubstr: "empty pod_id and idle_ms",
		},
		{
			name:       "negative latency",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,decision,,-5,\n",
			wantSubstr: "latency_ms must be >= 0",
		},
		{
			name:       "idle missing value",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,idle,,,\n",
			wantSubstr: "idle_ms is required",
		},
		{
			name:       "idle with pod id",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,idle,p1,,10\n",
			wantSubstr: "empty pod_id and latency_ms",
		},
		{
			name:       "pod event with latency",
			log:        scoreHeader + "\n0,offered,p1,5,\n1,bound,p1,,\n2,decision,,5,\n",
			wantSubstr: "requires empty latency_ms and idle_ms",
		},
		{
			name:       "duplicate offered",
			log:        scoreHeader + "\n0,offered,p1,,\n0,offered,p1,,\n1,bound,p1,,\n2,decision,,5,\n",
			wantSubstr: "duplicate offered",
		},
		{
			name:       "bound before offered",
			log:        scoreHeader + "\n0,bound,p1,,\n0,offered,p1,,\n1,decision,,5,\n",
			wantSubstr: "bound before offered",
		},
		{
			name:       "duplicate bound",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,bound,p1,,\n3,decision,,5,\n",
			wantSubstr: "duplicate bound",
		},
		{
			name:       "startup failure before bound",
			log:        scoreHeader + "\n0,offered,p1,,\n1,startup_failed,p1,,\n2,decision,,5,\n",
			wantSubstr: "startup_failed before",
		},
		{
			name:       "completed before bound",
			log:        scoreHeader + "\n0,offered,p1,,\n1,completed,p1,,\n2,decision,,5,\n",
			wantSubstr: "completed before",
		},
		{
			name:       "completed then deadline miss",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,completed,p1,,\n3,deadline_missed,p1,,\n4,decision,,5,\n",
			wantSubstr: "deadline_missed after completed",
		},
		{
			name:       "deadline miss then completed",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,deadline_missed,p1,,\n3,completed,p1,,\n4,decision,,5,\n",
			wantSubstr: "completed after deadline_missed",
		},
		{
			name:       "completed after startup failure",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,startup_failed,p1,,\n3,completed,p1,,\n4,decision,,5,\n",
			wantSubstr: "completed after startup_failed",
		},
		{
			name:       "bound after deadline miss",
			log:        scoreHeader + "\n0,offered,p1,,\n1,deadline_missed,p1,,\n2,bound,p1,,\n3,decision,,5,\n",
			wantSubstr: "bound after a terminal",
		},
		{
			name:       "no pods",
			log:        scoreHeader + "\n0,decision,,5,\n",
			wantSubstr: "no pod events",
		},
		{
			name:       "no decisions",
			log:        scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,completed,p1,,\n",
			wantSubstr: "no decision events",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ScoreLog(strings.NewReader(tc.log))
			if err == nil {
				t.Fatalf("ScoreLog accepted invalid log, want error containing %q", tc.wantSubstr)
			}
			if !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("error = %q, want substring %q", err, tc.wantSubstr)
			}
		})
	}
}

func TestScoreLogP95NearestRank(t *testing.T) {
	cases := []struct {
		latencies []int
		want      float64
	}{
		{[]int{10}, 10},
		{[]int{10, 20}, 20},
		{[]int{100, 1, 50, 2, 50}, 100},
		{[]int{5, 4, 3, 2, 1}, 5},
		{[]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}, 10},
	}
	for _, tc := range cases {
		var b strings.Builder
		b.WriteString(scoreHeader + "\n0,offered,p1,,\n1,bound,p1,,\n2,completed,p1,,\n")
		for _, latency := range tc.latencies {
			b.WriteString("3,decision,," + strconv.Itoa(latency) + ",\n")
		}
		metrics, err := ScoreLog(strings.NewReader(b.String()))
		if err != nil {
			t.Fatalf("latencies %v: %v", tc.latencies, err)
		}
		if math.Abs(metrics.P95DecisionLatency-tc.want) > 1e-9 {
			t.Errorf("latencies %v: p95 = %v, want %v", tc.latencies, metrics.P95DecisionLatency, tc.want)
		}
	}
}
