package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

var createdID = regexp.MustCompile(`^created desktop "(d-[0-9a-f]{8})" \(debian\) in `)

func TestCreateDesktopWithoutANameStatesTheID(t *testing.T) {
	rt := newTestRuntime()
	res := call(t, connect(t, rt), "create_desktop", map[string]any{})
	if res.IsError {
		t.Fatal(text(res))
	}
	m := createdID.FindStringSubmatch(text(res))
	if m == nil {
		t.Fatalf("text = %q, want the picked ID", text(res))
	}
	if _, ok := rt.Machines["adf-"+m[1]]; !ok {
		t.Fatalf("no machine for %s", m[1])
	}
	if len(images(res)) != 1 {
		t.Fatal("want a screenshot of the new desktop")
	}
}

func TestCreateDesktopWithATitle(t *testing.T) {
	rt := newTestRuntime()
	res := call(t, connect(t, rt), "create_desktop", map[string]any{
		"title": " Checkout test, user 2 ", "description": "Pays with the test card"})
	if res.IsError {
		t.Fatal(text(res))
	}
	m := createdID.FindStringSubmatch(text(res))
	if m == nil || !strings.Contains(text(res), `, titled "Checkout test, user 2"`) {
		t.Fatalf("text = %q, want the ID and the title", text(res))
	}
	labels := rt.Machines["adf-"+m[1]].Labels
	if labels[fleet.LabelTitle] != "Checkout test, user 2" || labels[fleet.LabelDescription] != "Pays with the test card" {
		t.Fatalf("labels = %v", labels)
	}
}

func TestCreateDesktopWithANameAndNoTitleSaysNoMore(t *testing.T) {
	res := call(t, connect(t, newTestRuntime()), "create_desktop", map[string]any{"name": "a"})
	if res.IsError || !strings.HasPrefix(text(res), `created desktop "a" (debian) in `) || strings.Contains(text(res), "titled") {
		t.Fatalf("text = %q", text(res))
	}
}

func TestCreateDesktopChecksTheTitleBeforeBuildingTemplate(t *testing.T) {
	for _, args := range []map[string]any{
		{"title": "two\nlines", "os": "ubuntu"},
		{"description": strings.Repeat("x", fleet.MaxDescription+1), "os": "ubuntu"},
	} {
		rt := newTestRuntime() // no Ubuntu template
		res := call(t, connect(t, rt), "create_desktop", args)
		if !res.IsError {
			t.Fatalf("want a tool error, got %s", text(res))
		}
		if _, ok := rt.Machines[fleet.TemplateFor("ubuntu")]; ok {
			t.Fatal("a bad title must fail before any template is built")
		}
	}
}

func TestCreateDesktopWithoutANameRecordsTheID(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, newTestRuntime(), Options{Version: "test", Activity: rec})
	res := call(t, cs, "create_desktop", map[string]any{"title": "Shop"})
	m := createdID.FindStringSubmatch(text(res))
	if res.IsError || m == nil {
		t.Fatalf("text = %q", text(res))
	}
	if ev := rec.all(); len(ev) != 1 || ev[0].Desktop != m[1] || ev[0].Action != "create_desktop" || !ev[0].OK {
		t.Fatalf("events = %+v, want one for %s", ev, m[1])
	}
}

func TestFailedCreateDesktopRecordsTheNameAskedFor(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, newTestRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "create_desktop", map[string]any{"name": "a"})
	if res := call(t, cs, "create_desktop", map[string]any{"name": "a"}); !res.IsError {
		t.Fatalf("want a tool error, got %s", text(res))
	}
	if ev := rec.all(); len(ev) != 2 || ev[1].Desktop != "a" || ev[1].OK {
		t.Fatalf("events = %+v, want a failed create for a", ev)
	}
}

func TestTitleSchemasStateTheLimits(t *testing.T) {
	res, err := connect(t, newTestRuntime()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"title":       fmt.Sprintf("at most %d characters", fleet.MaxTitle),
		"description": fmt.Sprintf("at most %d characters", fleet.MaxDescription),
	}
	seen := 0
	for _, tool := range res.Tools {
		if tool.Name != "create_desktop" && tool.Name != "edit_desktop" {
			continue
		}
		seen++
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		for field, limit := range want {
			if d := s.Properties[field].Description; !strings.Contains(d, limit) {
				t.Errorf("%s %s description = %q, want %q in it", tool.Name, field, d, limit)
			}
		}
	}
	if seen != 2 {
		t.Fatalf("found %d of the two tools", seen)
	}
}

func TestCreateDesktopSchemaNeedsNoName(t *testing.T) {
	res, err := connect(t, newTestRuntime()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "create_desktop" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Required   []string `json:"required"`
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Required) != 0 {
			t.Fatalf("required = %v, want nothing", s.Required)
		}
		if !strings.Contains(s.Properties["name"].Description, "leave it out") {
			t.Errorf("name description = %q", s.Properties["name"].Description)
		}
		for _, p := range []string{"title", "description"} {
			if s.Properties[p].Description == "" {
				t.Errorf("no %s property: %s", p, raw)
			}
		}
		return
	}
	t.Fatal("create_desktop is missing")
}

func TestListDesktopsShowsTitles(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "paused", Labels: map[string]string{
		fleet.LabelRole: fleet.RoleDesktop, fleet.LabelTitle: "Shop", fleet.LabelDescription: "Buys a backpack"}}
	rt.Machines["adf-b"] = &smolvm.Machine{Name: "adf-b", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	res := call(t, connect(t, rt), "list_desktops", map[string]any{})
	if res.IsError {
		t.Fatal(text(res))
	}
	var out struct {
		Desktops []map[string]string `json:"desktops"`
	}
	if err := json.Unmarshal([]byte(text(res)), &out); err != nil {
		t.Fatalf("not JSON: %v: %s", err, text(res))
	}
	want := []map[string]string{
		{"name": "a", "title": "Shop", "description": "Buys a backpack", "state": "paused", "os": "debian"},
		{"name": "b", "state": "running", "os": "debian"}, // no empty title or description
	}
	if !reflect.DeepEqual(out.Desktops, want) {
		t.Fatalf("desktops = %v, want %v", out.Desktops, want)
	}
}

func TestEditDesktop(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "paused", Labels: map[string]string{
		fleet.LabelRole: fleet.RoleDesktop, fleet.LabelTitle: "Old", fleet.LabelDescription: "Old description"}}
	rec := &memRecorder{}
	cs := connectWith(t, rt, Options{Version: "test", Activity: rec})
	res := call(t, cs, "edit_desktop", map[string]any{"desktop": "a", "title": "Checkout, user 2", "description": ""})
	if res.IsError {
		t.Fatal(text(res))
	}
	if got, want := text(res), `edited desktop "a": title "Checkout, user 2", no description`; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
	m := rt.Machines["adf-a"]
	if m.Labels[fleet.LabelTitle] != "Checkout, user 2" || m.Labels[fleet.LabelDescription] != "" || m.State != "paused" {
		t.Fatalf("machine = %+v", m)
	}
	ev := rec.all()
	if len(ev) != 1 || ev[0].Action != "edit_desktop" || ev[0].Desktop != "a" || ev[0].Detail != `title "Checkout, user 2", description cleared` {
		t.Fatalf("events = %+v", ev)
	}
}

func TestEditDesktopLeavesAbsentFieldsAlone(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{
		fleet.LabelRole: fleet.RoleDesktop, fleet.LabelTitle: "Keep"}}
	res := call(t, connect(t, rt), "edit_desktop", map[string]any{"desktop": "a", "description": "New"})
	if res.IsError || text(res) != `edited desktop "a": title "Keep", description "New"` {
		t.Fatalf("res = %v %q", res.IsError, text(res))
	}
}

func TestEditDesktopErrors(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	cs := connect(t, rt)
	for _, args := range []map[string]any{
		{"desktop": "nope", "title": "x"},
		{"desktop": "template", "title": "x"},
		{"desktop": "a"},
		{"desktop": "a", "title": "tab\there"},
	} {
		if res := call(t, cs, "edit_desktop", args); !res.IsError {
			t.Errorf("edit_desktop %v: want a tool error, got %q", args, text(res))
		}
	}
	if rt.Machines["adf-a"].Labels[fleet.LabelTitle] != "" {
		t.Fatal("a refused edit changed the title")
	}
}
