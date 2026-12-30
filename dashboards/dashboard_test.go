package dashboards_test

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"testing"

	"github.com/VictoriaMetrics/metricsql"
)

type panel struct {
	Title   string  `json:"title"`
	Panels  []panel `json:"panels"`
	Targets []struct {
		Expr string `json:"expr"`
	} `json:"targets"`
}

// Prometheus adds the labels instance and pod per exporter pod, so a time range that spans a restart or rollout holds
// one series per pod for each room or device. Every query has to merge them before they are shown, joined or summed.
func TestQueriesMergeSeriesOfExporterPods(t *testing.T) {
	raw, err := os.ReadFile("vicare.json")
	if err != nil {
		t.Fatal(err)
	}
	var dashboard struct {
		Panels []panel `json:"panels"`
	}
	if err := json.Unmarshal(raw, &dashboard); err != nil {
		t.Fatal(err)
	}

	queries := 0
	var checkPanels func([]panel)
	checkPanels = func(panels []panel) {
		for _, p := range panels {
			checkPanels(p.Panels)
			for _, target := range p.Targets {
				queries++
				if err := checkQuery(target.Expr); err != nil {
					t.Errorf("panel %q: %v\n  query: %s", p.Title, err, target.Expr)
				}
			}
		}
	}
	checkPanels(dashboard.Panels)

	if queries == 0 {
		t.Fatal("no queries found in vicare.json")
	}
}

func TestCheckQuery(t *testing.T) {
	tests := []struct {
		query string
		ok    bool
	}{
		{`max without (instance, pod) (vicare_trv_temperature_value_celsius)`, true},
		{`label_replace(max without (instance, pod) (vicare_up), "a", "$1", "b", "(.*)")`, true},
		{`max by (rooms_id) (vicare_rooms_sensors_temperature_value_celsius)`, true},
		{`avg(vicare_heating_sensors_temperature_outside_value_celsius)`, true},
		{`sum(max without (instance, pod) (vicare_device_up))`, true},
		{`increase((max without (instance, pod) (vicare_heating_burners_statistics_starts))[1h:])`, true},
		{`max without (instance, pod) (vicare_a) - on(rooms_id) max without (instance, pod) (vicare_b)`, true},
		{`sum(max by (rooms_id) (vicare_a)) or vector(0)`, true},
		{`max without (instance, pod) (vicare_a) > 0`, true},
		{`max without (instance, pod) (vicare_a ^ 2)`, true},
		{`vicare_a > 0`, false},
		{`vicare_trv_temperature_value_celsius`, false},
		{`label_replace(vicare_up, "a", "$1", "b", "(.*)")`, false},
		{`max by (pod, rooms_id) (vicare_rooms_sensors_temperature_value_celsius)`, false},
		{`max without (pod) (vicare_up)`, false},
		{`sum(vicare_device_up)`, false},
		{`count by (device_id) (vicare_device_up)`, false},
		{`max by (rooms_id) (vicare_a * on(rooms_id) group_left() vicare_b)`, false},
		{`max by (rooms_id) (vicare_a or vicare_b)`, false},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			err := checkQuery(tt.query)
			if tt.ok && err != nil {
				t.Errorf("want ok, got %v", err)
			}
			if !tt.ok && err == nil {
				t.Error("want an error, got none")
			}
		})
	}
}

// checkQuery returns an error if the series of different exporter pods reach the result, a binary operation or a
// sum or count without being merged first.
func checkQuery(query string) error {
	expr, err := metricsql.Parse(query)
	if err != nil {
		return err
	}
	perPod, err := perPodSeries(expr)
	if err != nil {
		return err
	}
	if perPod {
		return fmt.Errorf("the result holds one series per exporter pod")
	}
	return nil
}

// perPodSeries reports whether expr returns one series per exporter pod, and an error if such series are joined or
// summed on the way.
func perPodSeries(expr metricsql.Expr) (bool, error) {
	switch e := expr.(type) {
	case *metricsql.MetricExpr:
		return true, nil
	case *metricsql.NumberExpr, *metricsql.StringExpr, *metricsql.DurationExpr:
		return false, nil
	case *metricsql.RollupExpr:
		return perPodSeries(e.Expr)
	case *metricsql.FuncExpr:
		return anyPerPod(e.Args)
	case *metricsql.AggrFuncExpr:
		perPod, err := anyPerPod(e.Args)
		if err != nil || !perPod {
			return false, err
		}
		if !dropsPodLabels(e.Modifier) {
			return true, nil
		}
		if !slices.Contains([]string{"max", "min", "avg"}, e.Name) {
			return false, fmt.Errorf("%s adds up the series of different exporter pods: merge them with max first", e.Name)
		}
		return false, nil
	case *metricsql.BinaryOpExpr:
		// An operation with a number keeps the series as they are.
		if _, ok := e.Right.(*metricsql.NumberExpr); ok {
			return perPodSeries(e.Left)
		}
		if _, ok := e.Left.(*metricsql.NumberExpr); ok {
			return perPodSeries(e.Right)
		}
		perPod, err := anyPerPod([]metricsql.Expr{e.Left, e.Right})
		if err != nil {
			return false, err
		}
		if perPod {
			return false, fmt.Errorf("%q works on the series of different exporter pods: merge them first", e.Op)
		}
		return false, nil
	default:
		return false, fmt.Errorf("unsupported expression %T", expr)
	}
}

func anyPerPod(exprs []metricsql.Expr) (bool, error) {
	perPod := false
	for _, e := range exprs {
		p, err := perPodSeries(e)
		if err != nil {
			return false, err
		}
		perPod = perPod || p
	}
	return perPod, nil
}

func dropsPodLabels(m metricsql.ModifierExpr) bool {
	switch m.Op {
	case "":
		return true
	case "by":
		return !slices.Contains(m.Args, "instance") && !slices.Contains(m.Args, "pod")
	case "without":
		return slices.Contains(m.Args, "instance") && slices.Contains(m.Args, "pod")
	}
	return false
}
