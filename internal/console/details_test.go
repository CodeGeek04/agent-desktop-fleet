package console

import (
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

func TestCreateDesktopWithoutANamePicksAnID(t *testing.T) {
	rt := newRuntime()
	rec := &memRecorder{}
	_, ts := newServer(t, rt, Options{Recorder: rec})
	res := do(t, ts, "POST", "/api/desktops", `{"title":" Checkout, user 2 ","description":"<b>card</b>"}`, true)
	if res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var body struct{ Name, Title string }
	decode(t, res, &body)
	if !regexp.MustCompile(`^d-[0-9a-f]{8}$`).MatchString(body.Name) || body.Title != "Checkout, user 2" {
		t.Fatalf("body = %+v, want the picked ID and the title", body)
	}
	labels := rt.Machines[fleet.DesktopPrefix+body.Name].Labels
	if labels[fleet.LabelTitle] != "Checkout, user 2" || labels[fleet.LabelDescription] != "<b>card</b>" {
		t.Fatalf("labels = %v", labels)
	}
	if ev := rec.all(); len(ev) != 1 || ev[0].Desktop != body.Name || ev[0].Action != "create_desktop" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestCreateRefusesBadTitlesBeforeTemplateWork(t *testing.T) {
	rt := newRuntime()
	_, ts := newServer(t, rt, Options{})
	for _, body := range []string{
		`{"title":"two\nlines"}`,
		`{"description":"` + strings.Repeat("x", fleet.MaxDescription+1) + `"}`,
	} {
		if res := do(t, ts, "POST", "/api/desktops", body, true); res.StatusCode != http.StatusBadRequest {
			t.Fatalf("%.40s: status = %d", body, res.StatusCode)
		}
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

func TestListShowsTitleAndDescription(t *testing.T) {
	rt := newRuntime()
	rt.Machines["adf-b"] = &smolvm.Machine{Name: "adf-b", State: "paused", Labels: map[string]string{
		fleet.LabelRole: fleet.RoleDesktop, fleet.LabelTitle: "Shop", fleet.LabelDescription: "Buys a backpack"}}
	_, ts := newServer(t, rt, Options{})
	var list struct {
		Desktops []map[string]any `json:"desktops"`
	}
	decode(t, do(t, ts, "GET", "/api/desktops", "", true), &list)
	if len(list.Desktops) != 2 {
		t.Fatalf("desktops = %v", list.Desktops)
	}
	if a := list.Desktops[0]; a["name"] != "a" || a["title"] != nil || a["description"] != nil {
		t.Fatalf("a = %v, want no title or description", a)
	}
	if b := list.Desktops[1]; b["name"] != "b" || b["title"] != "Shop" || b["description"] != "Buys a backpack" {
		t.Fatalf("b = %v", b)
	}
}

func TestEditDesktop(t *testing.T) {
	rt := newRuntime()
	rt.Machines["adf-a"].State = "paused"
	rt.Machines["adf-a"].Labels[fleet.LabelDescription] = "Old"
	rec := &memRecorder{}
	_, ts := newServer(t, rt, Options{Recorder: rec})
	res := do(t, ts, "PATCH", "/api/desktops/a", `{"title":"New, v=2","description":""}`, true)
	if res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	var body map[string]any
	decode(t, res, &body)
	if body["name"] != "a" || body["title"] != "New, v=2" || body["description"] != nil || body["state"] != "paused" {
		t.Fatalf("body = %v", body)
	}
	m := rt.Machines["adf-a"]
	if m.Labels[fleet.LabelTitle] != "New, v=2" || m.Labels[fleet.LabelDescription] != "" || m.State != "paused" {
		t.Fatalf("machine = %+v", m)
	}
	ev := rec.all()
	if len(ev) != 1 || ev[0].Action != "edit_desktop" || ev[0].Source != activity.SourceConsole || ev[0].Desktop != "a" ||
		ev[0].Detail != `title "New, v=2", description cleared` {
		t.Fatalf("events = %+v", ev)
	}
}

func TestEditDesktopKeepsAbsentFields(t *testing.T) {
	rt := newRuntime()
	rt.Machines["adf-a"].Labels[fleet.LabelTitle] = "Keep"
	_, ts := newServer(t, rt, Options{})
	if res := do(t, ts, "PATCH", "/api/desktops/a", `{"description":"Added"}`, true); res.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if l := rt.Machines["adf-a"].Labels; l[fleet.LabelTitle] != "Keep" || l[fleet.LabelDescription] != "Added" {
		t.Fatalf("labels = %v", l)
	}
}

func TestEditDesktopErrors(t *testing.T) {
	rt := newRuntime()
	_, ts := newServer(t, rt, Options{})
	for _, tc := range []struct {
		path, body string
		auth       bool
		want       int
	}{
		{"/api/desktops/a", `{"title":"x"}`, false, http.StatusUnauthorized},
		{"/api/desktops/nope", `{"title":"x"}`, true, http.StatusNotFound},
		{"/api/desktops/template", `{"title":"x"}`, true, http.StatusBadRequest},
		{"/api/desktops/a", `{}`, true, http.StatusBadRequest},
		{"/api/desktops/a", `{"title":"tab\there"}`, true, http.StatusBadRequest},
		{"/api/desktops/a", `not json`, true, http.StatusBadRequest},
	} {
		if res := do(t, ts, "PATCH", tc.path, tc.body, tc.auth); res.StatusCode != tc.want {
			t.Errorf("PATCH %s %s: status = %d, want %d", tc.path, tc.body, res.StatusCode, tc.want)
		}
	}
	if rt.Machines["adf-a"].Labels[fleet.LabelTitle] != "" {
		t.Fatal("a refused edit changed the title")
	}
}

func TestFailedCreateRecordsTheTypedName(t *testing.T) {
	rt := newRuntime()
	rec := &memRecorder{}
	_, ts := newServer(t, rt, Options{Recorder: rec})
	if res := do(t, ts, "POST", "/api/desktops", `{"name":"a","title":"Shop"}`, true); res.StatusCode != http.StatusConflict {
		t.Fatalf("status = %d, want 409", res.StatusCode)
	}
	ev := rec.all()
	if len(ev) != 1 || ev[0].Desktop != "a" || ev[0].Action != "create_desktop" || ev[0].OK {
		t.Fatalf("events = %+v, want a failed create_desktop for a", ev)
	}
}

func TestUserTextIsBidiIsolated(t *testing.T) {
	// Labels set outside adf can hold direction overrides; each piece of user text must keep
	// them to itself, so they cannot reorder the ID or anything else beside it.
	page, err := webFS.ReadFile("web/index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		`<h1 id="focus-name" dir="auto">`,
		`<p class="desc focus-desc" id="focus-desc" dir="auto" hidden>`,
		`<a class="name" dir="auto">`,
		`<p class="desc" dir="auto" hidden>`,
	} {
		if !strings.Contains(string(page), want) {
			t.Errorf("index.html is missing %s", want)
		}
	}
	css, err := webFS.ReadFile("web/style.css")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\[dir="auto"\]\s*\{[^}]*unicode-bidi:\s*isolate`).Match(css) {
		t.Error(`style.css must isolate [dir="auto"] text with unicode-bidi: isolate`)
	}
}
