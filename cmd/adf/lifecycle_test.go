package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
)

func TestOSFlagHelpListsTheCatalog(t *testing.T) {
	h := osFlagHelp()
	for _, want := range []string{"debian", "ubuntu", "adf os"} {
		if !strings.Contains(h, want) {
			t.Errorf("osFlagHelp() = %q, want it to mention %q", h, want)
		}
	}
}

// testApp returns an app on the fake runtime with fast polling and an activity recorder.
func testApp(rt *fleettest.Fake) (*app, *events) {
	m := fleet.NewManager(rt, nil)
	m.Poll, m.Settle, m.ReadyTimeout = time.Millisecond, 0, time.Second
	ev := &events{}
	return &app{fleet: m, activity: ev}, ev
}

func run(t *testing.T, a *app, name string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	c := findCommand(t, lifecycleCommands(a), name)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	err = c.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

func TestCreateRefusesAnUnknownOS(t *testing.T) {
	rt := fleettest.New()
	a, ev := testApp(rt)
	_, _, err := run(t, a, "create", "x", "--os", "windows")
	if !errors.Is(err, fleet.ErrUnknownOS) || !strings.Contains(err.Error(), "debian, ubuntu") {
		t.Fatalf("err = %v, want ErrUnknownOS listing the catalog", err)
	}
	if len(rt.Machines) != 0 || len(rt.Calls()) != 0 {
		t.Fatalf("machines = %v, calls = %v, want none", rt.Machines, rt.Calls())
	}
	if len(ev.list) != 0 {
		t.Fatalf("events = %v, want none", ev.list)
	}
}

func TestCreateRefusesATemplateName(t *testing.T) {
	rt := fleettest.New()
	a, _ := testApp(rt)
	_, _, err := run(t, a, "create", "template-ubuntu")
	if !errors.Is(err, fleet.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
	if len(rt.Machines) != 0 {
		t.Fatalf("machines = %v, want none (no template built)", rt.Machines)
	}
}

func TestCreateEmptyOSIsTheDefault(t *testing.T) {
	rt := fleettest.New()
	a, ev := testApp(rt)
	out, _, err := run(t, a, "create", "a", "--os", "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(out, "created a (debian) in ") {
		t.Fatalf("out = %q, want the resolved OS", out)
	}
	if len(ev.list) != 1 || ev.list[0].Detail != "debian" {
		t.Fatalf("events = %v, want one with detail debian", ev.list)
	}
}

func TestCreateBuildsTheTemplateOnce(t *testing.T) {
	rt := fleettest.New()
	a, ev := testApp(rt)
	out, _, err := run(t, a, "create", "a", "b", "--os", "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	creates, branches := 0, 0
	for _, c := range rt.Calls() {
		if c == "create adf-template-ubuntu" {
			creates++
		}
		if strings.HasPrefix(c, "branch adf-template-ubuntu->") {
			branches++
			if !strings.Contains(c, "adf.os=ubuntu") {
				t.Errorf("branch %q lacks the adf.os=ubuntu label", c)
			}
		}
	}
	if creates != 1 || branches != 2 {
		t.Fatalf("creates = %d, branches = %d, want 1 and 2; calls: %v", creates, branches, rt.Calls())
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "created a (ubuntu) in ") || !strings.HasPrefix(lines[1], "created b (ubuntu) in ") {
		t.Fatalf("out = %q", out)
	}
	if len(ev.list) != 2 || ev.list[0].Detail != "ubuntu" || ev.list[1].Detail != "ubuntu" {
		t.Fatalf("events = %v, want two with detail ubuntu", ev.list)
	}
}

func TestOSListsTheCatalog(t *testing.T) {
	rt := fleettest.New()
	a, _ := testApp(rt)
	out, _, err := run(t, a, "os")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"OS", "TEMPLATE", "debian (default)", "ubuntu", "missing"} {
		if !strings.Contains(out, want) {
			t.Errorf("out = %q, want it to contain %q", out, want)
		}
	}
}

func TestOSStillListsTheCatalogWhenSmolvmFails(t *testing.T) {
	rt := fleettest.New()
	rt.ListFunc = func() error { return errors.New("smolvm is not running") }
	a, _ := testApp(rt)
	out, errOut, err := run(t, a, "os")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "debian (default)") || strings.Count(out, "unknown") != 2 {
		t.Fatalf("out = %q, want both rows with template unknown", out)
	}
	if !strings.Contains(errOut, "smolvm is not running") {
		t.Fatalf("stderr = %q, want a warning", errOut)
	}
}

func findCommand(t *testing.T, cmds []*cobra.Command, name string) *cobra.Command {
	t.Helper()
	for _, c := range cmds {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("no command %q", name)
	return nil
}
