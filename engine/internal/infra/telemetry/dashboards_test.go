package telemetry

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const root = "../../../../"

// known is what Prometheus calls our metrics, with their attributes.
func known(t *testing.T) map[string][]attr {
	t.Helper()
	out := map[string][]attr{}
	add := func(name, unit, kind string, attrs []attr) {
		name = strings.ReplaceAll(name, ".", "_")
		switch unit {
		case "By":
			name += "_bytes"
		case "s":
			name += "_seconds"
		}
		// Prometheus doesn't repeat a unit that the name has already.
		name = strings.Replace(name, "bytes_bytes", "bytes", 1)
		switch kind {
		case "counter":
			out[name+"_total"] = attrs
		case "timer":
			for _, end := range []string{"_bucket", "_count", "_sum"} {
				out[name+end] = append(slices.Clone(attrs), open("le"))
			}
		default:
			out[name] = attrs
		}
	}
	in := instrumentsOf(t)
	for _, m := range all {
		kind := "gauge"
		if in.counters[m.index] != nil {
			kind = "counter"
		} else if in.timers[m.index] != nil {
			kind = "timer"
		}
		add(m.Name, m.Unit, kind, m.attrs)
	}

	conduit, err := os.ReadFile(root + "conduit/src/telemetry.rs")
	if err != nil {
		t.Fatal(err)
	}
	attributes := map[string][]attr{
		"platrium.conduit.transfers":      {open("direction"), open("via"), open("result")},
		"platrium.conduit.transfer.bytes": {open("direction"), open("via")},
		"platrium.wopi.operations":        {open("operation"), open("result")},
	}
	for _, m := range regexp.MustCompile(`u64_counter\("([a-z._]+)"\).with_unit\("([^"]+)"\)`).FindAllStringSubmatch(string(conduit), -1) {
		if attributes[m[1]] == nil {
			t.Errorf("this test doesn't know the attributes of %s", m[1])
		}
		add(m[1], m[2], "counter", attributes[m[1]])
	}
	return out
}

// The dashboards and alerts in the root of the repository break without a word when a
// metric gets another name. Go doesn't notice when files outside of the module change, and
// would repeat an old result, so the test target runs this package with -count=1.
func TestDashboardsAndAlertsUseMetricsThatExist(t *testing.T) {
	metrics := known(t)
	name := regexp.MustCompile(`\b((?:platrium|http_server|db_client|go)_[a-z_]+)(?:\{([^}]*)\})?`)
	match := regexp.MustCompile(`([a-z_]+)(=~|!=|!~|=)\\?"([^"\\]*)`)
	grouped := regexp.MustCompile(`\b(?:by|on) ?\(([a-z_, ]+)\)`)
	labels := []string{"job", "service_instance_id"} // that all have
	for _, attrs := range metrics {
		for _, a := range attrs {
			labels = append(labels, a.key)
		}
	}

	check := func(file, expr string) (used int) {
		for _, m := range name.FindAllStringSubmatch(expr, -1) {
			if slices.ContainsFunc(labels, func(k string) bool { return promLabel(k) == m[1] }) { // such as http_route in a "by"
				continue
			}
			attrs, ok := metrics[m[1]]
			if !ok {
				t.Errorf("%s: there is no metric %s", file, m[1])
				continue
			}
			used++
			for _, l := range match.FindAllStringSubmatch(m[2], -1) {
				i := slices.IndexFunc(attrs, func(a attr) bool { return promLabel(a.key) == l[1] })
				if i < 0 {
					if l[1] != "job" {
						t.Errorf("%s: %s has no %s", file, m[1], l[1])
					}
					continue
				}
				for _, v := range strings.Split(l[3], "|") {
					if attrs[i].values != nil && !slices.Contains(attrs[i].values, v) {
						t.Errorf("%s: %s of %s is never %q", file, l[1], m[1], v)
					}
				}
			}
		}
		for _, g := range grouped.FindAllStringSubmatch(expr, -1) {
			for l := range strings.SplitSeq(g[1], ",") {
				if l = strings.TrimSpace(l); !slices.ContainsFunc(labels, func(k string) bool { return promLabel(k) == l }) {
					t.Errorf("%s: no metric has %s", file, l)
				}
			}
		}
		return used
	}

	files, _ := filepath.Glob(root + "telemetry/grafana/dashboards/*.json")
	if len(files) == 0 {
		t.Fatal("there are no dashboards")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Panels []struct {
				Title      string
				Datasource struct{ UID string }
				Targets    []struct{ Expr string }
			}
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
		for _, p := range d.Panels {
			for _, q := range p.Targets {
				if check(filepath.Base(f)+", "+p.Title, q.Expr) == 0 {
					t.Errorf("%s, %s: a query uses no metric", f, p.Title)
				}
			}
			// The ID of a data source is another one in every Grafana.
			if len(p.Targets) > 0 && p.Datasource.UID != "${datasource}" {
				t.Errorf("%s, %s: it uses the data source %q", f, p.Title, p.Datasource.UID)
			}
		}
	}

	alerts, err := os.ReadFile(root + "telemetry/prometheus/alerts.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if check("alerts.yaml", string(alerts)) == 0 {
		t.Error("the alerts use no metric")
	}
}

func promLabel(key string) string { return strings.ReplaceAll(key, ".", "_") }
