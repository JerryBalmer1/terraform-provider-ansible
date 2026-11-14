package plan_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/event"
	"github.com/JerryBalmer1/terraform-provider-ansible/sdk/plan"
)

func loadPlan(t *testing.T) plan.Plan {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "testdata", "plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var p plan.Plan
	if err := dec.Decode(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMockPlanValid(t *testing.T) {
	p := loadPlan(t)
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	if len(p.Stages) != 2 {
		t.Fatalf("stages = %d", len(p.Stages))
	}
	runs := 0
	for _, s := range p.Stages {
		runs += len(s.Runs)
	}
	if runs != 3 {
		t.Fatalf("runs = %d, want 3", runs)
	}
}

func TestPlanRoundTrip(t *testing.T) {
	p := loadPlan(t)
	b1, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	var got plan.Plan
	if err := json.Unmarshal(b1, &got); err != nil {
		t.Fatal(err)
	}
	b2, _ := json.Marshal(got)
	if !bytes.Equal(b1, b2) || !reflect.DeepEqual(p, got) {
		t.Fatalf("round trip changed the plan:\n%s\n%s", b1, b2)
	}
	for _, v := range []any{
		plan.Stage{ID: "s", Runs: []plan.RunSpec{}},
		plan.RunSpec{RunID: "r", Playbook: "a.yml", Inventory: plan.InventoryRef{Inline: "all: {}"}, Target: plan.Target{Kind: event.TargetReceptor, Endpoint: "tcp://x:1", Node: "n"}},
		plan.InventoryRef{Path: "inv"},
		plan.Target{Kind: event.TargetLocal},
		plan.Timeouts{Idle: "1m"},
	} {
		b1, _ := json.Marshal(v)
		ptr := reflect.New(reflect.TypeOf(v))
		if err := json.Unmarshal(b1, ptr.Interface()); err != nil {
			t.Fatal(err)
		}
		b2, _ := json.Marshal(ptr.Elem().Interface())
		if !bytes.Equal(b1, b2) {
			t.Fatalf("%T round trip:\n%s\n%s", v, b1, b2)
		}
	}
}

func baseRun(id string) plan.RunSpec {
	return plan.RunSpec{
		RunID: id, Playbook: "site.yml", Inventory: plan.InventoryRef{Path: "inv.yml"},
		Target: plan.Target{Kind: event.TargetContainer, Image: "ee:1"},
	}
}

func basePlan() plan.Plan {
	return plan.Plan{
		SchemaVersion: plan.SchemaVersion, ID: "p", Name: "P",
		Stages: []plan.Stage{
			{ID: "s1", Runs: []plan.RunSpec{baseRun("a")}},
			{ID: "s2", Runs: []plan.RunSpec{baseRun("b"), baseRun("c")}},
		},
	}
}

func TestValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		mut  func(*plan.Plan)
		want string
	}{
		{"version", func(p *plan.Plan) { p.SchemaVersion = "0.9" }, "schema_version"},
		{"no id", func(p *plan.Plan) { p.ID = "" }, "id: is required"},
		{"no name", func(p *plan.Plan) { p.Name = "" }, "name: is required"},
		{"no stages", func(p *plan.Plan) { p.Stages = nil }, "at least one stage"},
		{"empty stage", func(p *plan.Plan) { p.Stages[0].Runs = nil }, "at least one run"},
		{"no stage id", func(p *plan.Plan) { p.Stages[0].ID = "" }, "stages[0].id: is required"},
		{"dup stage", func(p *plan.Plan) { p.Stages[1].ID = "s1" }, "duplicate stage id"},
		{"dup run", func(p *plan.Plan) { p.Stages[1].Runs[0].RunID = "a" }, "duplicate run id"},
		{"no run id", func(p *plan.Plan) { p.Stages[0].Runs[0].RunID = "" }, "run_id: is required"},
		{"no playbook", func(p *plan.Plan) { p.Stages[0].Runs[0].Playbook = "" }, "playbook: is required"},
		{"two inventories", func(p *plan.Plan) { p.Stages[0].Runs[0].Inventory.Inline = "all: {}" }, "exactly one of path or inline"},
		{"no inventory", func(p *plan.Plan) { p.Stages[0].Runs[0].Inventory = plan.InventoryRef{} }, "exactly one of path or inline"},
		{"container no image", func(p *plan.Plan) { p.Stages[0].Runs[0].Target.Image = "" }, "target.image"},
		{"receptor no endpoint", func(p *plan.Plan) { p.Stages[0].Runs[0].Target = plan.Target{Kind: event.TargetReceptor} }, "target.endpoint"},
		{"local with image", func(p *plan.Plan) { p.Stages[0].Runs[0].Target.Kind = event.TargetLocal }, "local target takes no image"},
		{"bad target", func(p *plan.Plan) { p.Stages[0].Runs[0].Target.Kind = "k8s" }, "unknown target kind"},
		{"bad timeout", func(p *plan.Plan) { p.Stages[0].Runs[0].Timeouts = &plan.Timeouts{Job: "soon"} }, "timeouts.job"},
		{"negative timeout", func(p *plan.Plan) { p.Stages[0].Runs[0].Timeouts = &plan.Timeouts{Idle: "-1m"} }, "timeouts.idle"},
		{"unknown run dep", func(p *plan.Plan) { p.Stages[1].Runs[0].DependsOn = []string{"zz"} }, `unknown run "zz"`},
		{"self dep", func(p *plan.Plan) { p.Stages[1].Runs[0].DependsOn = []string{"b"} }, "depends on itself"},
		{"later-stage dep", func(p *plan.Plan) { p.Stages[0].Runs[0].DependsOn = []string{"b"} }, "later stage"},
		{"unknown stage dep", func(p *plan.Plan) { p.Stages[1].DependsOn = []string{"zz"} }, `unknown stage "zz"`},
		{"forward stage dep", func(p *plan.Plan) { p.Stages[0].DependsOn = []string{"s2"} }, "is not earlier"},
		{"cycle", func(p *plan.Plan) {
			p.Stages[1].Runs[0].DependsOn = []string{"c"}
			p.Stages[1].Runs[1].DependsOn = []string{"b"}
		}, "dependency cycle: b -> c -> b"},
	}
	if err := basePlan().Validate(); err != nil {
		t.Fatalf("baseline: %v", err)
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p := basePlan()
			c.mut(&p)
			err := p.Validate()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("got %v, want an error containing %q", err, c.want)
			}
			var pe plan.Error
			if !errors.As(err, &pe) || len(pe) == 0 {
				t.Fatalf("error is %T, want plan.Error", err)
			}
		})
	}
}

func TestValidDependencies(t *testing.T) {
	p := basePlan()
	p.Stages[1].DependsOn = []string{"s1"}
	p.Stages[1].Runs[1].DependsOn = []string{"a", "b"} // earlier stage and same stage
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
}
