package fleet

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/host"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

var ctx = context.Background()

func testManager(rt *fleettest.Fake) *Manager {
	m := NewManager(rt, nil)
	m.Poll, m.Settle, m.ReadyTimeout = time.Millisecond, 0, time.Second
	return m
}

func warmTemplate(rt *fleettest.Fake) {
	rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "running", Branchable: true,
		Labels: map[string]string{LabelRole: RoleTemplate}}
}

func TestEnsureTemplateCreatesAndProvisions(t *testing.T) {
	rt := fleettest.New()
	var gotSetup, gotStart string
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		joined := strings.Join(argv, " ")
		switch {
		case argv[0] == "cat":
			return nil, errors.New("no such file")
		case strings.Contains(joined, "adf-setup.sh") && stdin != "":
			gotSetup = stdin
		case strings.Contains(joined, "desktop-start") && stdin != "":
			gotStart = stdin
		}
		return nil, nil
	}
	if err := testManager(rt).EnsureTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"create adf-template",
		"start adf-template branchable=true",
		"exec adf-template cat /etc/adf-image-version",
		"exec adf-template sh -c cat > /tmp/adf-setup.sh",
		"exec adf-template sh /tmp/adf-setup.sh",
		"exec adf-template sh -c cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start",
		"exec adf-template sh -c " + image.ResetBrowserScript,
		"exec adf-template sh -c echo " + image.Version + " > /etc/adf-image-version",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if gotSetup != image.SetupScript || gotStart != image.StartScript {
		t.Fatal("setup or start script was not sent as stdin")
	}
	if rt.Machines[TemplateName].Labels[LabelRole] != RoleTemplate {
		t.Fatal("template is missing its role label")
	}
}

func TestEnsureTemplateSkipsProvisionedTemplate(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Version + "\n"), nil }
	if err := testManager(rt).EnsureTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{"exec adf-template cat /etc/adf-image-version"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestEnsureTemplateRestartsNonBranchableTemplate(t *testing.T) {
	rt := fleettest.New()
	rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "running", Branchable: false}
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Version), nil }
	if err := testManager(rt).EnsureTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if got := rt.Calls(); got[0] != "stop adf-template" || got[1] != "start adf-template branchable=true" {
		t.Fatalf("calls = %q", got)
	}
}

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"a", "agent-7", "x1", strings.Repeat("a", 40)} {
		if err := ValidateName(ok); err != nil {
			t.Errorf("%q should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-a", "a-", "A", "a_b", "a.b", "template", strings.Repeat("a", 41), "a b"} {
		if err := ValidateName(bad); err == nil {
			t.Errorf("%q should be invalid", bad)
		}
	}
}

func TestWarmTemplateMissingTellsUserToInit(t *testing.T) {
	err := testManager(fleettest.New()).WarmTemplate(ctx)
	if err == nil || !strings.Contains(err.Error(), "adf init") {
		t.Fatalf("err = %v, want a hint to run adf init", err)
	}
}

func TestWarmTemplateStartsDesktopAndWaits(t *testing.T) {
	rt := fleettest.New()
	rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "stopped"}
	searches := 0
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), "xdotool search") {
			searches++
			if searches < 3 {
				return nil, errors.New("no window yet")
			}
		}
		return nil, nil
	}
	if err := testManager(rt).WarmTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if got[0] != "start adf-template branchable=true" || got[1] != "exec adf-template desktop-start" {
		t.Fatalf("calls = %q", got)
	}
	if searches != 3 {
		t.Fatalf("searched %d times, want 3", searches)
	}
}

func TestWarmTemplateTimesOut(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if argv[0] == "env" {
			return nil, errors.New("no window")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.ReadyTimeout = 20 * time.Millisecond
	if err := m.WarmTemplate(ctx); err == nil {
		t.Fatal("expected a timeout error")
	}
}

func TestCreateDesktopBranchesFromTemplate(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	d, err := testManager(rt).CreateDesktop(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if d != (Desktop{Name: "a", Machine: "adf-a", State: "running"}) {
		t.Fatalf("desktop = %+v", d)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; last != "branch adf-template->adf-a adf.role=desktop" {
		t.Fatalf("last call = %q", last)
	}
}

func TestCreateDesktopRejectsBadAndDuplicateNames(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if _, err := m.CreateDesktop(ctx, "Bad_Name"); err == nil {
		t.Fatal("expected invalid name error")
	}
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, "a"); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("err = %v, want already exists", err)
	}
}

func TestListReturnsOnlyDesktopsSorted(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.Machines["adf-b"] = &smolvm.Machine{Name: "adf-b", State: "stopped", Labels: map[string]string{LabelRole: RoleDesktop}}
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{LabelRole: RoleDesktop}}
	rt.Machines["other"] = &smolvm.Machine{Name: "other", State: "running", Labels: map[string]string{LabelRole: RoleDesktop}}
	ds, err := testManager(rt).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Desktop{{Name: "a", Machine: "adf-a", State: "running"}, {Name: "b", Machine: "adf-b", State: "stopped"}}
	if !reflect.DeepEqual(ds, want) {
		t.Fatalf("got %+v, want %+v", ds, want)
	}
}

func TestDeleteStopsRunningDesktopFirst(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{LabelRole: RoleDesktop}}
	if err := testManager(rt).Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	want := []string{"stop adf-a", "delete adf-a cascade=false"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestDeleteUnknownDesktop(t *testing.T) {
	if err := testManager(fleettest.New()).Delete(ctx, "nope"); err == nil {
		t.Fatal("expected not found error")
	}
}

func TestComputerRunsInsideTheDesktop(t *testing.T) {
	rt := fleettest.New()
	if err := testManager(rt).Computer("a").Key(ctx, "Return"); err != nil {
		t.Fatal(err)
	}
	if got := rt.Calls(); got[0] != "exec adf-a env DISPLAY=:1 xdotool key -- Return" {
		t.Fatalf("call = %q", got[0])
	}
}

func TestExecStdinPassesInputToTheDesktop(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{LabelRole: RoleDesktop}}
	var got string
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		got = name + " " + stdin
		return []byte("ok"), nil
	}
	out, err := testManager(rt).ExecStdin(ctx, "a", strings.NewReader("hello"), "sh", "-c", "cat > /tmp/f")
	if err != nil || string(out) != "ok" || got != "adf-a hello" {
		t.Fatalf("out=%q err=%v stdin seen=%q", out, err, got)
	}
	if calls := rt.Calls(); calls[len(calls)-1] != "exec adf-a sh -c cat > /tmp/f" {
		t.Fatalf("calls = %q", calls)
	}
}

func TestConcurrentCreatesStartTemplateOnce(t *testing.T) {
	rt := fleettest.New()
	rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "stopped",
		Labels: map[string]string{LabelRole: RoleTemplate}}
	rt.StartDelay = 20 * time.Millisecond
	m := testManager(rt)
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := m.CreateDesktop(ctx, fmt.Sprintf("d%d", i)); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	starts := 0
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "start adf-template") {
			starts++
		}
	}
	if starts != 1 {
		t.Fatalf("template started %d times, want 1", starts)
	}
}

func TestStatsPassesThroughWithValidation(t *testing.T) {
	rt := fleettest.New()
	rt.StatsFunc = func(name string) (smolvm.Stats, error) {
		if name != "adf-a" {
			t.Errorf("stats asked for %q", name)
		}
		return smolvm.Stats{CPUPercent: 5}, nil
	}
	m := testManager(rt)
	s, err := m.Stats(ctx, "a")
	if err != nil || s.CPUPercent != 5 {
		t.Fatalf("stats=%+v err=%v", s, err)
	}
	if _, err := m.Stats(ctx, "Bad"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
}

func TestTemplateState(t *testing.T) {
	rt := fleettest.New()
	m := testManager(rt)
	if s, err := m.TemplateState(ctx); err != nil || s != "missing" {
		t.Fatalf("state=%q err=%v", s, err)
	}
	warmTemplate(rt)
	if s, _ := m.TemplateState(ctx); s != "running" {
		t.Fatalf("state = %q", s)
	}
}

func TestErrorsAreTyped(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if err := ValidateName("Bad"); !errors.Is(err, ErrInvalidName) {
		t.Errorf("ValidateName: %v", err)
	}
	if err := m.Delete(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete: %v", err)
	}
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, "a"); !errors.Is(err, ErrExists) {
		t.Errorf("duplicate CreateDesktop: %v", err)
	}
}

func TestMemoryExcludesBalloon(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(name, _ string, argv []string) ([]byte, error) {
		if name != "adf-a" || strings.Join(argv, " ") != "cat /proc/meminfo" {
			t.Errorf("unexpected exec %s %q", name, argv)
		}
		return []byte("MemTotal:        2037920 kB\nMemFree:           12236 kB\nMemAvailable:      10240 kB\n" +
			"AnonPages:        299368 kB\nBalloon:         1637048 kB\n"), nil
	}
	mem, err := testManager(rt).Memory(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	wantUsed := int64(2037920-10240-1637048) * 1024
	if mem.TotalBytes != 2037920*1024 || mem.UsedBytes != wantUsed {
		t.Fatalf("mem = %+v, want used %d", mem, wantUsed)
	}
}

func TestMemoryRejectsGarbage(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, _ []string) ([]byte, error) { return []byte("nonsense"), nil }
	if _, err := testManager(rt).Memory(ctx, "a"); err == nil {
		t.Fatal("expected an error for output without MemTotal and MemAvailable")
	}
}

func TestStartBringsStoppedDesktopBack(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "stopped", Labels: map[string]string{LabelRole: RoleDesktop}}
	if err := testManager(rt).Start(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"start adf-a branchable=false",
		"exec adf-a desktop-start",
		"exec adf-a env DISPLAY=:1 xdotool search --onlyvisible --class firefox",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q\nwant %q", got, want)
	}
}

func TestActionOnStoppedDesktopStartsItAndRetries(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "stopped", Labels: map[string]string{LabelRole: RoleDesktop}}
	if err := testManager(rt).Computer("a").Key(ctx, "Return"); err != nil {
		t.Fatalf("action on a stopped desktop should start it and succeed: %v", err)
	}
	got := rt.Calls()
	if got[0] != "exec adf-a env DISPLAY=:1 xdotool key -- Return" || got[1] != "start adf-a branchable=false" ||
		got[len(got)-1] != "exec adf-a env DISPLAY=:1 xdotool key -- Return" {
		t.Fatalf("calls = %q", got)
	}
}

func TestActionOnMissingDesktopIsNotRetried(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, _ []string) ([]byte, error) {
		return nil, &smolvm.Error{Code: "NOT_FOUND", Message: "vm not found: adf-zzz"}
	}
	if err := testManager(rt).Computer("zzz").Key(ctx, "Return"); !smolvm.IsNotFound(err) {
		t.Fatalf("err = %v, want not found", err)
	}
	if got := rt.Calls(); len(got) != 1 {
		t.Fatalf("calls = %q, want a single attempt", got)
	}
}

func TestProgressReportsTemplateSteps(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if argv[0] == "cat" {
			return nil, errors.New("not provisioned")
		}
		return nil, nil
	}
	var msgs []string
	pctx := WithProgress(ctx, func(msg string) { msgs = append(msgs, msg) })
	if err := testManager(rt).EnsureTemplate(pctx); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(msgs, " | ")
	for _, want := range []string{"creating template", "installing desktop packages"} {
		if !strings.Contains(joined, want) {
			t.Errorf("progress %q is missing %q", joined, want)
		}
	}
}

func desktopMachine(name, state string, created time.Time) *smolvm.Machine {
	return &smolvm.Machine{Name: DesktopPrefix + name, State: state, CreatedAt: created.Unix(),
		Labels: map[string]string{LabelRole: RoleDesktop}}
}

func TestCreateRefusedWhenMemoryIsLow(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	m.Host = func() (host.Stats, error) {
		return host.Stats{TotalMemBytes: 8 << 30, AvailableMemBytes: 2200 << 20}, nil
	}
	_, err := m.CreateDesktop(ctx, "a")
	if !errors.Is(err, ErrNoCapacity) || !strings.Contains(err.Error(), "delete") {
		t.Fatalf("err = %v, want ErrNoCapacity with advice", err)
	}
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "branch") {
			t.Fatal("a refused desktop must not be branched")
		}
	}
}

func TestCreateRefusedAtMaxRunning(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.Machines["adf-a"] = desktopMachine("a", "running", time.Now())
	m := testManager(rt)
	m.Limits.MaxRunning = 1
	if _, err := m.CreateDesktop(ctx, "b"); !errors.Is(err, ErrNoCapacity) {
		t.Fatalf("err = %v, want ErrNoCapacity", err)
	}
}

func TestCapacity(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.Machines["adf-a"] = desktopMachine("a", "running", time.Now())
	rt.Machines["adf-b"] = desktopMachine("b", "running", time.Now())
	rt.Machines["adf-c"] = desktopMachine("c", "paused", time.Now())
	rt.Machines["adf-d"] = desktopMachine("d", "stopped", time.Now())
	m := testManager(rt)
	m.Host = func() (host.Stats, error) {
		return host.Stats{TotalMemBytes: 16 << 30, AvailableMemBytes: 5 << 30, CPUs: 8}, nil
	}
	c, err := m.Capacity(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// (5 GiB available - 2 GiB reserve) / 512 MiB per desktop = 6
	if c.Running != 2 || c.Paused != 1 || c.Stopped != 1 || c.MoreThatFit != 6 || !c.HostKnown || c.Host.CPUs != 8 {
		t.Fatalf("capacity = %+v", c)
	}
	m.Limits.MaxRunning = 3
	if c, _ := m.Capacity(ctx); c.MoreThatFit != 1 {
		t.Fatalf("with a cap of 3 and 2 running, more that fit = %d, want 1", c.MoreThatFit)
	}
}

func TestPausedDesktopWakesOnAction(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = desktopMachine("a", "running", time.Now())
	m := testManager(rt)
	if err := m.Pause(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if rt.Machines["adf-a"].State != "paused" {
		t.Fatal("desktop was not paused")
	}
	if err := m.Computer("a").Key(ctx, "Return"); err != nil {
		t.Fatalf("action on a paused desktop: %v", err)
	}
	got := rt.Calls()
	if got[0] != "pause adf-a" || got[2] != "resume adf-a" || got[len(got)-1] != "exec adf-a env DISPLAY=:1 xdotool key -- Return" {
		t.Fatalf("calls = %q", got)
	}
	for _, c := range got {
		if c == "exec adf-a desktop-start" {
			t.Fatal("resuming keeps memory, so the session must not be restarted")
		}
	}
}

func TestPauseIdle(t *testing.T) {
	now := time.Now()
	rt := fleettest.New()
	warmTemplate(rt)
	rt.Machines["adf-old"] = desktopMachine("old", "running", now.Add(-time.Hour))
	rt.Machines["adf-busy"] = desktopMachine("busy", "running", now.Add(-time.Hour))
	rt.Machines["adf-new"] = desktopMachine("new", "running", now.Add(-time.Minute))
	rt.Machines["adf-zzz"] = desktopMachine("zzz", "paused", now.Add(-time.Hour))
	lastActive := map[string]time.Time{"busy": now.Add(-2 * time.Minute), "old": now.Add(-30 * time.Minute)}
	paused, err := testManager(rt).PauseIdle(ctx, lastActive, 10*time.Minute, now)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(paused, []string{"old"}) {
		t.Fatalf("paused = %q, want only old", paused)
	}
}

func TestSleepStopsWhenPauseIsUnsupported(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = desktopMachine("a", "running", time.Now())
	m := testManager(rt)
	m.PauseUnsupported = "not on this host"
	how, err := m.Sleep(ctx, "a")
	if err != nil || how != "stopped" {
		t.Fatalf("how=%q err=%v, want stopped", how, err)
	}
	if got := rt.Calls(); len(got) != 1 || got[0] != "stop adf-a" {
		t.Fatalf("calls = %q", got)
	}
	m.PauseUnsupported = ""
	rt.Machines["adf-b"] = desktopMachine("b", "running", time.Now())
	if how, err := m.Sleep(ctx, "b"); err != nil || how != "paused" {
		t.Fatalf("supported: how=%q err=%v", how, err)
	}
}

func TestPauseIdleDoesNothingWhenPauseIsUnsupported(t *testing.T) {
	now := time.Now()
	rt := fleettest.New()
	rt.Machines["adf-old"] = desktopMachine("old", "running", now.Add(-time.Hour))
	m := testManager(rt)
	m.PauseUnsupported = "not on this host"
	paused, err := m.PauseIdle(ctx, nil, 10*time.Minute, now)
	if err != nil || len(paused) != 0 || len(rt.Calls()) != 0 {
		t.Fatalf("paused=%q err=%v calls=%q", paused, err, rt.Calls())
	}
}

func TestEnsureTemplateUsesPrebuiltImage(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Version), nil }
	m := testManager(rt)
	m.PrebuiltImage = func(_ context.Context, progress func(string)) (string, error) {
		progress("downloading the desktop image: 50% of 300 MB")
		return "/cache/adf-desktop.tar.gz", nil
	}
	var msgs []string
	if err := m.EnsureTemplate(WithProgress(ctx, func(msg string) { msgs = append(msgs, msg) })); err != nil {
		t.Fatal(err)
	}
	if img := rt.Machines[TemplateName].Image; img != "/cache/adf-desktop.tar.gz" {
		t.Fatalf("template image = %q", img)
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "adf-setup.sh") {
			t.Fatal("a prebuilt image must not be provisioned again")
		}
	}
	if !strings.Contains(strings.Join(msgs, " | "), "downloading the desktop image") {
		t.Fatalf("download progress was not forwarded: %q", msgs)
	}
}

func TestEnsureTemplateFallsBackWhenPrebuiltIsUnavailable(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if argv[0] == "cat" {
			return nil, errors.New("not provisioned")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.PrebuiltImage = func(context.Context, func(string)) (string, error) { return "", errors.New("404 Not Found") }
	if err := m.EnsureTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	if img := rt.Machines[TemplateName].Image; img != DefaultImage {
		t.Fatalf("template image = %q, want %q", img, DefaultImage)
	}
	provisioned := false
	for _, c := range rt.Calls() {
		if c == "exec adf-template sh /tmp/adf-setup.sh" {
			provisioned = true
		}
	}
	if !provisioned {
		t.Fatal("the fallback must provision the template")
	}
}

func TestWarmTemplateRestartsTemplateThatRefusesCommands(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	refused := false
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if argv[0] == "desktop-start" && !refused {
			refused = true
			return nil, &smolvm.Error{Code: "SMOLVM_ERROR", Message: "agent operation failed: run command: image not found"}
		}
		return nil, nil
	}
	rt.StopFunc = func(_ string, force bool) error {
		if !force {
			return &smolvm.Error{Code: "SMOLVM_ERROR", Message: "guest did not confirm filesystem synchronization"}
		}
		return nil
	}
	if err := testManager(rt).WarmTemplate(ctx); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"exec adf-template desktop-start",
		"stop adf-template",
		"force-stop adf-template",
		"start adf-template branchable=true",
		"exec adf-template desktop-start",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got[:len(want)], want) {
		t.Fatalf("calls = %q, want them to start with %q", got, want)
	}
}

func TestWarmTemplateKeepsTemplateWhenTheScriptFails(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if argv[0] == "desktop-start" {
			return nil, errors.New("exit status 1: Xvfb failed")
		}
		return nil, nil
	}
	err := testManager(rt).WarmTemplate(ctx)
	if err == nil || !strings.Contains(err.Error(), "Xvfb failed") {
		t.Fatalf("err = %v, want the script's error", err)
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "stop") {
			t.Fatalf("a failing script must not restart the template: %q", rt.Calls())
		}
	}
}

func TestDeleteRemovesDesktopThatWillNotStop(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{LabelRole: RoleDesktop}}
	rt.StopFunc = func(string, bool) error { return errors.New("stale file handle") }
	if err := testManager(rt).Delete(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, ok := rt.Machines["adf-a"]; ok {
		t.Fatal("desktop still exists")
	}
}

func desktopIn(rt *fleettest.Fake, name, state string) {
	rt.Machines[DesktopPrefix+name] = &smolvm.Machine{Name: DesktopPrefix + name, State: state,
		Labels: map[string]string{LabelRole: RoleDesktop}}
}

func TestSaveRunningDesktop(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "running")
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", "/s"); err != nil {
		t.Fatal(err)
	}
	want := []string{"checkpoint adf-a to /s/a.checkpoint store=/s"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestSavePausedDesktopPausesItAgain(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "paused")
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if got[0] != "resume adf-a" || got[len(got)-2] != "checkpoint adf-a to /s/a.checkpoint" || got[len(got)-1] != "pause adf-a" {
		t.Fatalf("calls = %q", got)
	}
	if rt.Machines["adf-a"].State != "paused" {
		t.Fatalf("state = %s, want paused", rt.Machines["adf-a"].State)
	}
}

func TestSaveStoppedDesktopStopsItAgain(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "stopped")
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if got[0] != "start adf-a branchable=false" || got[len(got)-1] != "stop adf-a" {
		t.Fatalf("calls = %q", got)
	}
	if rt.Machines["adf-a"].State != "stopped" {
		t.Fatalf("state = %s, want stopped", rt.Machines["adf-a"].State)
	}
}

func TestSaveUnknownDesktop(t *testing.T) {
	err := testManager(fleettest.New()).Save(ctx, "nope", "/s/a.checkpoint", "")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

func TestRestoreCreatesAndStartsADesktop(t *testing.T) {
	rt := fleettest.New()
	d, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "b")
	if err != nil {
		t.Fatal(err)
	}
	if d != (Desktop{Name: "b", Machine: "adf-b", State: "running"}) {
		t.Fatalf("desktop = %+v", d)
	}
	want := []string{
		"restore adf-b from /s/a.checkpoint adf.role=desktop",
		"start adf-b branchable=false",
		"exec adf-b env DISPLAY=" + image.Display + " xdotool search --onlyvisible --class firefox",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	ds, _ := testManager(rt).List(ctx)
	if len(ds) != 1 || ds[0].Name != "b" {
		t.Fatalf("list = %+v, want the restored desktop", ds)
	}
}

func TestRestoreRefusesTakenAndBadNames(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "running")
	m := testManager(rt)
	if _, err := m.Restore(ctx, "/s/a.checkpoint", "a"); !errors.Is(err, ErrExists) {
		t.Fatalf("err = %v, want ErrExists", err)
	}
	if _, err := m.Restore(ctx, "/s/a.checkpoint", "Bad_Name"); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
}

func TestRestoreRefusedWhenFull(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "running")
	m := testManager(rt)
	m.Limits.MaxRunning = 1
	if _, err := m.Restore(ctx, "/s/a.checkpoint", "b"); !errors.Is(err, ErrNoCapacity) {
		t.Fatalf("err = %v, want ErrNoCapacity", err)
	}
	if _, ok := rt.Machines["adf-b"]; ok {
		t.Fatal("a refused restore must not create the machine")
	}
}

func TestEnableBrowserControlRestoresTheNormalBrowserWhenTheScriptFails(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[0] == "sh" && argv[2] == image.BrowserControlScript {
			return nil, errors.New("exit status 1")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	calls := strings.Join(rt.Calls(), "\n")
	failed := strings.Index(calls, "exec adf-a sh -c "+image.BrowserControlScript)
	restored := strings.Index(calls, "exec adf-a sh -c "+image.NormalBrowserScript)
	if failed < 0 || restored < failed {
		t.Fatalf("the normal browser was not started after the failure:\n%s", calls)
	}
	if strings.Contains(calls, "publish") {
		t.Fatal("a port was published for a browser that is not listening")
	}
}

func TestEnableBrowserControlReportsAFailedRestoreToo(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[0] == "sh" {
			return nil, errors.New("script failed")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	_, err := m.EnableBrowserControl(ctx, "a")
	if err == nil || !strings.Contains(err.Error(), "browser control") || !strings.Contains(err.Error(), "restore") {
		t.Fatalf("err = %v, want browser control and restore errors", err)
	}
	if !errors.Is(err, ErrBrowserNotRestored) {
		t.Fatalf("err = %v, want ErrBrowserNotRestored", err)
	}
}

func TestEnableBrowserControlRetriesPublishOnceWithAFreshPort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.PublishFunc = func(_ string, host, _ int) error {
		if host == 49153 {
			return errors.New("address in use")
		}
		return nil
	}
	m := testManager(rt)
	next := 49152
	m.FreePort = func() (int, error) { next++; return next, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	port, err := m.EnableBrowserControl(ctx, "a")
	if err != nil || port != 49154 {
		t.Fatalf("port, err = %d, %v, want 49154, nil", port, err)
	}
}

func TestEnableBrowserControlConcurrentCallsShareOnePort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	var mu sync.Mutex
	next := 49152
	m.FreePort = func() (int, error) { mu.Lock(); defer mu.Unlock(); next++; return next, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	ports := make([]int, 4)
	for i := range ports {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ports[i], _ = m.EnableBrowserControl(ctx, "a")
		}()
	}
	wg.Wait()
	for _, p := range ports {
		if p == 0 || p != ports[0] {
			t.Fatalf("ports = %v, want one shared port", ports)
		}
	}
	if n := strings.Count(strings.Join(rt.Calls(), "\n"), "publish"); n != 1 {
		t.Fatalf("%d publishes, want 1", n)
	}
}

func TestEnableBrowserControlRestartsFirefoxAndPublishesAPort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	port, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if port != 49152 {
		t.Fatalf("port = %d, want 49152", port)
	}
	calls := strings.Join(rt.Calls(), "\n")
	if !strings.Contains(calls, "exec adf-a sh -c "+image.BrowserControlScript) {
		t.Fatalf("Firefox was not restarted with browser control:\n%s", calls)
	}
	if !strings.Contains(calls, "publish adf-a 49152:9222") {
		t.Fatalf("the port was not published:\n%s", calls)
	}
	ds, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].BrowserPort != 49152 {
		t.Fatalf("List = %+v, want desktop a with browser port 49152", ds)
	}
}

func TestEnableBrowserControlTwiceKeepsThePort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	next := 49152
	m.FreePort = func() (int, error) { next++; return next, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	first, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("ports %d then %d, want the same port", first, second)
	}
	calls := strings.Join(rt.Calls(), "\n")
	if n := strings.Count(calls, "publish"); n != 1 {
		t.Fatalf("%d publishes, want 1", n)
	}
	if n := strings.Count(calls, "sh -c "+image.BrowserControlScript); n != 2 {
		t.Fatalf("%d script runs, want 2", n)
	}
}

func TestEnableBrowserControlNeedsARunningDesktop(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	rt.Machines["adf-a"].State = "stopped"
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("err = %v, want a not running error", err)
	}
}

func TestEnableBrowserControlDifferentDesktopsDoNotWaitForEachOther(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	release := make(chan struct{})
	started := make(chan struct{})
	rt.ExecFunc = func(name, _ string, argv []string) ([]byte, error) {
		if name == "adf-a" && len(argv) == 3 && argv[2] == image.BrowserControlScript {
			close(started)
			<-release
		}
		return nil, nil
	}
	m := testManager(rt)
	var next atomic.Int64
	next.Store(49152)
	m.FreePort = func() (int, error) { return int(next.Add(1)), nil }
	for _, n := range []string{"a", "b"} {
		if _, err := m.CreateDesktop(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	go func() { _, _ = m.EnableBrowserControl(ctx, "a") }()
	defer close(release)
	<-started
	done := make(chan error, 1)
	go func() { _, err := m.EnableBrowserControl(ctx, "b"); done <- err }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("desktop b waited for desktop a")
	}
}

func TestEnableBrowserControlGiveUpWaitingWhenTheCallerCancels(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	release := make(chan struct{})
	started := make(chan struct{})
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[2] == image.BrowserControlScript {
			close(started)
			<-release
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	go func() { _, _ = m.EnableBrowserControl(ctx, "a") }()
	defer close(release)
	<-started
	cctx, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := m.EnableBrowserControl(cctx, "a"); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("want an error from the cancelled wait")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a cancelled caller kept waiting for the desktop's gate")
	}
}

func TestEnableBrowserControlRestoreOutlivesACancelledCaller(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	cctx, cancel := context.WithCancel(ctx)
	var restored atomic.Bool
	var probes atomic.Int32
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		switch {
		case len(argv) == 3 && argv[2] == image.BrowserControlScript:
			cancel()
			return nil, context.Canceled
		case len(argv) == 3 && argv[2] == image.NormalBrowserScript:
			restored.Store(true)
		case restored.Load() && strings.Contains(strings.Join(argv, " "), "xdotool"):
			if probes.Add(1) == 1 {
				return nil, errors.New("no window yet")
			}
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	_, err := m.EnableBrowserControl(cctx, "a")
	if err == nil || strings.Contains(err.Error(), "could not restore") {
		t.Fatalf("err = %v, want the control error alone (the restore must finish)", err)
	}
	if errors.Is(err, ErrBrowserNotRestored) {
		t.Fatalf("err = %v, the restore worked", err)
	}
	if probes.Load() < 2 {
		t.Fatalf("%d readiness probes after the restore, want the wait to retry", probes.Load())
	}
}

func TestEnableBrowserControlPublishFailsTwice(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.PublishFunc = func(string, int, int) error { return errors.New("address in use") }
	m := testManager(rt)
	var next atomic.Int64
	next.Store(49152)
	m.FreePort = func() (int, error) { return int(next.Add(1)), nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	_, err := m.EnableBrowserControl(ctx, "a")
	if err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	calls := strings.Join(rt.Calls(), "\n")
	if n := strings.Count(calls, "publish"); n != 2 {
		t.Fatalf("%d publishes, want 2", n)
	}
	if !strings.Contains(calls, "sh -c "+image.NormalBrowserScript) {
		t.Fatalf("no restore after the failed publish:\n%s", calls)
	}
}

func TestEnableBrowserControlDoesNotRetryAfterCancel(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	cctx, cancel := context.WithCancel(ctx)
	rt.PublishFunc = func(string, int, int) error { cancel(); return context.Canceled }
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(cctx, "a"); err == nil {
		t.Fatal("want an error")
	}
	if n := strings.Count(strings.Join(rt.Calls(), "\n"), "publish"); n != 1 {
		t.Fatalf("%d publishes, want 1", n)
	}
}

func TestEnableBrowserControlFreePortFailureRestores(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 0, errors.New("no ports") }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	if !strings.Contains(strings.Join(rt.Calls(), "\n"), "sh -c "+image.NormalBrowserScript) {
		t.Fatal("no restore after FreePort failed")
	}
}

func TestEnableBrowserControlSkipsPortsAnyMachineAlreadyPublishes(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	for _, n := range []string{"a", "b"} {
		if _, err := m.CreateDesktop(ctx, n); err != nil {
			t.Fatal(err)
		}
	}
	rt.Machines["adf-b"].PortMappings = []smolvm.PortMapping{{Host: 49152, Guest: 8080, Protocol: "tcp"}}
	ports := []int{49152, 49153}
	m.FreePort = func() (int, error) { p := ports[0]; ports = ports[1:]; return p, nil }
	port, err := m.EnableBrowserControl(ctx, "a")
	if err != nil || port != 49153 {
		t.Fatalf("port, err = %d, %v, want 49153, nil", port, err)
	}
}

func TestBrowserPortIgnoresOtherMappings(t *testing.T) {
	mc := smolvm.Machine{PortMappings: []smolvm.PortMapping{
		{Host: 1111, Guest: image.BrowserPort, Protocol: "udp"},
		{Host: 2222, Guest: 8080, Protocol: "tcp"},
	}}
	if p := browserPort(mc); p != 0 {
		t.Fatalf("browserPort = %d, want 0", p)
	}
	mc.PortMappings = append(mc.PortMappings, smolvm.PortMapping{Host: 3333, Guest: image.BrowserPort, Protocol: "tcp"})
	if p := browserPort(mc); p != 3333 {
		t.Fatalf("browserPort = %d, want 3333", p)
	}
}

func browserDesktop(rt *fleettest.Fake, name, state string) {
	rt.Machines["adf-"+name] = desktopMachine(name, state, time.Now().Add(-time.Hour))
	rt.Machines["adf-"+name].PortMappings = []smolvm.PortMapping{{Host: 49152, Guest: image.BrowserPort, Protocol: "tcp"}}
}

func TestPauseAndSleepRefuseABrowserControlDesktop(t *testing.T) {
	want := `desktop "a" has browser control and cannot be paused: smolvm cannot resume it (stop or delete it instead)`
	for _, unsupported := range []string{"", "not on this host"} {
		rt := fleettest.New()
		browserDesktop(rt, "a", "running")
		m := testManager(rt)
		m.PauseUnsupported = unsupported
		if err := m.Pause(ctx, "a"); err == nil || err.Error() != want || !errors.Is(err, ErrBrowserControlNoPause) {
			t.Fatalf("Pause err = %v, want %q", err, want)
		}
		if _, err := m.Sleep(ctx, "a"); err == nil || err.Error() != want {
			t.Fatalf("Sleep err = %v, want %q", err, want)
		}
		if got := rt.Calls(); len(got) != 0 {
			t.Fatalf("calls = %q, want none", got)
		}
	}
}

func TestPauseIdleSkipsBrowserControlDesktopsAndLogsOnce(t *testing.T) {
	now := time.Now()
	rt := fleettest.New()
	browserDesktop(rt, "bc", "running")
	rt.Machines["adf-old"] = desktopMachine("old", "running", now.Add(-time.Hour))
	m := testManager(rt)
	var log strings.Builder
	m.Log = &log
	for i := 0; i < 3; i++ {
		paused, err := m.PauseIdle(ctx, nil, 10*time.Minute, now)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && !reflect.DeepEqual(paused, []string{"old"}) {
			t.Fatalf("paused = %q, want only old", paused)
		}
	}
	calls := strings.Join(rt.Calls(), "\n")
	if strings.Contains(calls, "pause adf-bc") {
		t.Fatalf("a browser control desktop was paused:\n%s", calls)
	}
	if n := strings.Count(log.String(), `"bc"`); n != 1 {
		t.Fatalf("log mentions bc %d times, want once:\n%s", n, log.String())
	}
}

func TestSaveRefusesABrowserControlDesktop(t *testing.T) {
	for _, state := range []string{"running", "stopped"} {
		rt := fleettest.New()
		browserDesktop(rt, "a", state)
		err := testManager(rt).Save(ctx, "a", "/tmp/a.checkpoint", "")
		if err == nil || !strings.Contains(err.Error(), "cannot be saved") || !errors.Is(err, ErrBrowserControlNoPause) {
			t.Fatalf("%s: err = %v, want a cannot be saved error", state, err)
		}
		if got := rt.Calls(); len(got) != 0 {
			t.Fatalf("%s: calls = %q, want none", state, got)
		}
	}
}

func TestPauseAndSaveStillWorkForANormalDesktop(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-n"] = desktopMachine("n", "running", time.Now())
	m := testManager(rt)
	if err := m.Pause(ctx, "n"); err != nil {
		t.Fatal(err)
	}
	if err := m.Save(ctx, "n", "/tmp/n.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	calls := strings.Join(rt.Calls(), "\n")
	if !strings.Contains(calls, "pause adf-n") || !strings.Contains(calls, "checkpoint") {
		t.Fatalf("calls:\n%s", calls)
	}
}

func TestPauseIdleMentionsABrowserControlDesktopOnlyOnceItIsIdle(t *testing.T) {
	now := time.Now()
	rt := fleettest.New()
	browserDesktop(rt, "bc", "running")
	rt.Machines["adf-bc"].CreatedAt = now.Add(-time.Minute).Unix()
	m := testManager(rt)
	var log strings.Builder
	m.Log = &log
	if _, err := m.PauseIdle(ctx, nil, 10*time.Minute, now); err != nil {
		t.Fatal(err)
	}
	if log.Len() != 0 {
		t.Fatalf("a fresh desktop logged:\n%s", log.String())
	}
	for i := 0; i < 2; i++ {
		if _, err := m.PauseIdle(ctx, nil, 10*time.Minute, now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	if n := strings.Count(log.String(), `"bc"`); n != 1 {
		t.Fatalf("idle desktop logged %d times, want once:\n%s", n, log.String())
	}
	if strings.Contains(strings.Join(rt.Calls(), "\n"), "pause") {
		t.Fatal("a browser control desktop was paused")
	}
}
