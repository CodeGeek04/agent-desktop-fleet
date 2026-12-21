package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// runIn runs the command called name from cmds.
func runIn(t *testing.T, cmds []*cobra.Command, name string, args ...string) (stdout string, err error) {
	t.Helper()
	c := findCommand(t, cmds, name)
	var out, errb bytes.Buffer
	c.SetOut(&out)
	c.SetErr(&errb)
	c.SetArgs(args)
	err = c.ExecuteContext(context.Background())
	return out.String(), err
}

func warm(rt *fleettest.Fake) {
	rt.Machines[fleet.TemplateName] = &smolvm.Machine{Name: fleet.TemplateName, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate}}
}

func desktop(rt *fleettest.Fake, name, state string, labels map[string]string) {
	l := map[string]string{fleet.LabelRole: fleet.RoleDesktop}
	for k, v := range labels {
		l[k] = v
	}
	rt.Machines[fleet.DesktopPrefix+name] = &smolvm.Machine{Name: fleet.DesktopPrefix + name, State: state, Labels: l}
}

var createdLine = regexp.MustCompile(`^created (d-[0-9a-f]{8}) \(debian\) in \S+\n$`)

func TestCreateWithoutNamesMakesOneDesktopWithAnID(t *testing.T) {
	rt := fleettest.New()
	warm(rt)
	a, ev := testApp(rt)
	out, _, err := run(t, a, "create")
	if err != nil {
		t.Fatal(err)
	}
	m := createdLine.FindStringSubmatch(out)
	if m == nil {
		t.Fatalf("out = %q, want the picked ID", out)
	}
	if _, ok := rt.Machines[fleet.DesktopPrefix+m[1]]; !ok {
		t.Fatalf("no machine for %s", m[1])
	}
	if len(ev.list) != 1 || ev.list[0].Desktop != m[1] || ev.list[0].Action != "create_desktop" {
		t.Fatalf("events = %+v, want one for %s", ev.list, m[1])
	}
}

func TestFailedCreateRecordsTheNameAskedFor(t *testing.T) {
	rt := fleettest.New()
	warm(rt)
	desktop(rt, "a", "running", nil)
	a, ev := testApp(rt)
	if _, _, err := run(t, a, "create", "a"); !errors.Is(err, fleet.ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if len(ev.list) != 1 || ev.list[0].Desktop != "a" || ev.list[0].OK {
		t.Fatalf("events = %+v, want a failed create for a", ev.list)
	}
}

func TestCreateWithATitleLabelsEveryDesktop(t *testing.T) {
	rt := fleettest.New()
	warm(rt)
	a, _ := testApp(rt)
	out, _, err := run(t, a, "create", "a", "b", "--title", " Checkout, user=2 ", "--description", "Test card")
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"a", "b"} {
		labels := rt.Machines[fleet.DesktopPrefix+n].Labels
		if labels[fleet.LabelTitle] != "Checkout, user=2" || labels[fleet.LabelDescription] != "Test card" {
			t.Fatalf("%s labels = %v", n, labels)
		}
	}
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "created a (debian) in ") || !strings.HasSuffix(lines[0], `, titled "Checkout, user=2"`) {
		t.Fatalf("out = %q", out)
	}
}

func TestCreateChecksTheTitleBeforeAnyWork(t *testing.T) {
	rt := fleettest.New()
	a, ev := testApp(rt)
	_, _, err := run(t, a, "create", "a", "--title", "tab\there", "--os", "ubuntu")
	if !errors.Is(err, fleet.ErrInvalidText) {
		t.Fatalf("err = %v, want ErrInvalidText", err)
	}
	if len(rt.Calls()) != 0 || len(ev.list) != 0 {
		t.Fatalf("calls = %q, events = %v, want none", rt.Calls(), ev.list)
	}
}

func TestLsShowsTitlesLast(t *testing.T) {
	rt := fleettest.New()
	desktop(rt, "a", "running", map[string]string{fleet.LabelTitle: "Shop"})
	desktop(rt, "b", "paused", map[string]string{fleet.LabelTitle: strings.Repeat("long ", 20)})
	desktop(rt, "c", "stopped", map[string]string{fleet.LabelTitle: "set\x1b[31m by\nsmolvm"})
	desktop(rt, "d", "running", nil)
	desktop(rt, "e", "running", map[string]string{fleet.LabelTitle: "invoice\u202efdp.exe \U0001F468\u200d\U0001F469"})
	a, _ := testApp(rt)
	out, _, err := run(t, a, "ls")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) != 6 || strings.Join(strings.Fields(lines[0]), " ") != "NAME STATE OS TITLE" {
		t.Fatalf("out = %q", out)
	}
	if !strings.HasSuffix(lines[1], "Shop") || !strings.HasPrefix(lines[1], "a ") {
		t.Errorf("row a = %q", lines[1])
	}
	if want := strings.TrimSpace(strings.Repeat("long ", 8)[:37]) + "..."; !strings.HasSuffix(lines[2], want) {
		t.Errorf("row b = %q, want it to end in %q", lines[2], want)
	}
	if strings.ContainsAny(lines[3], "\x1b\n") || !strings.HasSuffix(lines[3], "set [31m by smolvm") {
		t.Errorf("row c = %q, want control characters shown as spaces", lines[3])
	}
	if strings.Join(strings.Fields(lines[4]), " ") != "d running debian" {
		t.Errorf("row d = %q", lines[4])
	}
	if !strings.HasSuffix(lines[5], "invoice fdp.exe \U0001F468\u200d\U0001F469") {
		t.Errorf("row e = %+q, want the direction override shown as a space and the emoji joiner kept", lines[5])
	}
}

func TestLsKeepsColumnsAlignedWithoutTitles(t *testing.T) {
	for _, titled := range []bool{false, true} {
		rt := fleettest.New()
		desktop(rt, "p-101f577a", "running", nil)
		desktop(rt, "b", "paused", map[string]string{fleet.LabelOS: "ubuntu"})
		if titled {
			desktop(rt, "c", "running", map[string]string{fleet.LabelTitle: "Shop"})
		}
		a, _ := testApp(rt)
		out, _, err := run(t, a, "ls")
		if err != nil {
			t.Fatal(err)
		}
		lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
		col := strings.Index(lines[0], "OS")
		title := strings.Index(lines[0], "TITLE")
		for _, l := range lines[1:] {
			if strings.HasSuffix(l, " ") {
				t.Errorf("titled=%v: line %q ends in spaces", titled, l)
			}
			if len(l) < col+6 || l[col-1] != ' ' || l[col] == ' ' {
				t.Errorf("titled=%v: OS not under its header (column %d) in %q", titled, col, l)
			}
		}
		if len("debian")+2 > title-col {
			t.Errorf("titled=%v: TITLE header at %d overlaps the OS column at %d:\n%s", titled, title, col, out)
		}
	}
}

func TestEditChangesAndClears(t *testing.T) {
	rt := fleettest.New()
	desktop(rt, "a", "paused", map[string]string{fleet.LabelTitle: "Old", fleet.LabelDescription: "Old description"})
	a, ev := testApp(rt)
	out, _, err := run(t, a, "edit", "a", "--title", "New, v=2", "--description", "")
	if err != nil {
		t.Fatal(err)
	}
	if out != "edited a: title \"New, v=2\", no description\n" {
		t.Fatalf("out = %q", out)
	}
	labels := rt.Machines["adf-a"].Labels
	if labels[fleet.LabelTitle] != "New, v=2" || labels[fleet.LabelDescription] != "" || rt.Machines["adf-a"].State != "paused" {
		t.Fatalf("machine = %+v", rt.Machines["adf-a"])
	}
	if len(ev.list) != 1 || ev.list[0].Action != "edit_desktop" || ev.list[0].Desktop != "a" || ev.list[0].Detail != `title "New, v=2", description cleared` {
		t.Fatalf("events = %+v", ev.list)
	}
}

func TestEditKeepsWhatItIsNotGiven(t *testing.T) {
	rt := fleettest.New()
	desktop(rt, "a", "running", map[string]string{fleet.LabelTitle: "Keep"})
	a, _ := testApp(rt)
	out, _, err := run(t, a, "edit", "a", "--description", "Added")
	if err != nil || out != "edited a: title \"Keep\", description \"Added\"\n" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}

func TestEditRefusesNothingToChangeAndUnknownDesktops(t *testing.T) {
	rt := fleettest.New()
	desktop(rt, "a", "running", nil)
	a, _ := testApp(rt)
	if _, _, err := run(t, a, "edit", "a"); !errors.Is(err, fleet.ErrNoChange) {
		t.Errorf("err = %v, want ErrNoChange", err)
	}
	if _, _, err := run(t, a, "edit", "a", "--title", "a\nb"); !errors.Is(err, fleet.ErrInvalidText) {
		t.Errorf("err = %v, want ErrInvalidText", err)
	}
	if _, _, err := run(t, a, "edit", "nope", "--title", "x"); !errors.Is(err, fleet.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

// checkpointFile makes an empty file called base in a temporary directory; the fake runtime
// only needs it to exist.
func checkpointFile(t *testing.T, base string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), base)
	if err := os.WriteFile(p, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

var restoredLine = regexp.MustCompile(`^restored (\S+) \(debian\) from .+ in \S+\n$`)

func TestRestoreNamesTheDesktopAfterTheFile(t *testing.T) {
	rt := fleettest.New()
	a, ev := testApp(rt)
	out, err := runIn(t, saveCommands(a), "restore", checkpointFile(t, "shop.checkpoint"))
	if m := restoredLine.FindStringSubmatch(out); err != nil || m == nil || m[1] != "shop" {
		t.Fatalf("out = %q, err = %v", out, err)
	}
	if len(ev.list) != 1 || ev.list[0].Desktop != "shop" {
		t.Fatalf("events = %+v", ev.list)
	}
}

func TestRestorePicksAnIDWhenTheFileNameCannotBeOne(t *testing.T) {
	for _, tc := range []struct {
		file  string
		taken string // by a desktop, or by a machine that is not one
	}{
		{"My Shop.checkpoint", ""},     // not a valid ID
		{"shop.checkpoint", "desktop"}, // shop is taken: a second copy
		{"shop.checkpoint", "machine"}, // adf-shop is a smolvm machine that is not a desktop
	} {
		rt := fleettest.New()
		switch tc.taken {
		case "desktop":
			desktop(rt, "shop", "running", nil)
		case "machine":
			rt.Machines["adf-shop"] = &smolvm.Machine{Name: "adf-shop", State: "stopped"}
		}
		a, ev := testApp(rt)
		out, err := runIn(t, saveCommands(a), "restore", checkpointFile(t, tc.file))
		m := restoredLine.FindStringSubmatch(out)
		if err != nil || m == nil || !regexp.MustCompile(`^d-[0-9a-f]{8}$`).MatchString(m[1]) {
			t.Fatalf("%s taken by %q: out = %q, err = %v, want an automatic ID", tc.file, tc.taken, out, err)
		}
		if len(ev.list) != 1 || ev.list[0].Desktop != m[1] {
			t.Fatalf("%s: events = %+v", tc.file, ev.list)
		}
	}
}

func TestRestoreWithATakenNameFails(t *testing.T) {
	rt := fleettest.New()
	desktop(rt, "b", "running", nil)
	a, _ := testApp(rt)
	_, err := runIn(t, saveCommands(a), "restore", checkpointFile(t, "shop.checkpoint"), "--name", "b")
	if !errors.Is(err, fleet.ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
}

func TestRestoreSaysTheTitle(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), "/etc/adf-meta.json") {
			return []byte(`{"title":"Shop"}`), nil
		}
		return nil, nil
	}
	a, _ := testApp(rt)
	out, err := runIn(t, saveCommands(a), "restore", checkpointFile(t, "shop.checkpoint"))
	if err != nil || !strings.HasPrefix(out, "restored shop (debian) from ") || !strings.HasSuffix(out, `, titled "Shop"`+"\n") {
		t.Fatalf("out = %q, err = %v", out, err)
	}
}
