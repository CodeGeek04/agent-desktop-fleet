package fleet

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"strconv"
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
	if err := testManager(rt).EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"create adf-template",
		"start adf-template branchable=true",
		"exec adf-template cat /etc/adf-image-version",
		"exec adf-template cat /etc/adf-base-version",
		"exec adf-template flock /run/adf-provision.lock sh -c cat > /tmp/adf-setup.sh && sh /tmp/adf-setup.sh",
		"exec adf-template sh -c echo " + image.Debian.Version + " > /etc/adf-base-version",
		"exec adf-template cat /etc/adf-image-version", // another process may have finished meanwhile
		"exec adf-template sh -c cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start",
		"exec adf-template sh -c " + image.Debian.ResetBrowser,
		"exec adf-template sh -c echo " + image.Debian.Version + " > /etc/adf-image-version",
		"exec adf-template sync",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if gotSetup != image.Debian.Setup || gotStart != image.Debian.Start {
		t.Fatal("setup or start script was not sent as stdin")
	}
	if rt.Machines[TemplateName].Labels[LabelRole] != RoleTemplate {
		t.Fatal("template is missing its role label")
	}
}

func TestEnsureTemplateSkipsProvisionedTemplate(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Debian.Version + "\n"), nil }
	if err := testManager(rt).EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	want := []string{"exec adf-template cat /etc/adf-image-version"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
}

func TestEnsureTemplateSharesInitialization(t *testing.T) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	rt := fleettest.New()
	var provisioned bool // accessed while holding the template lock
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		switch {
		case argv[0] == "cat" && provisioned:
			return []byte(image.Debian.Version), nil
		case argv[0] == "cat":
			return nil, errors.New("no such file")
		case strings.HasSuffix(strings.Join(argv, " "), "> /etc/adf-image-version"):
			provisioned = true
		}
		return nil, nil
	}
	first, second := testManager(rt), testManager(rt)
	first.TemplateLockPath = filepath.Join(t.TempDir(), "template.lock")
	second.TemplateLockPath = first.TemplateLockPath

	started, release := make(chan struct{}), make(chan struct{})
	first.PrebuiltImage = func(ctx context.Context, _ image.OS, _ func(string)) (string, error) {
		close(started)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-release:
			return "/prebuilt.tar", nil
		}
	}
	done := make(chan error, 1)
	go func() { done <- first.EnsureTemplate(ctx, "") }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("first manager did not start preparing the template: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	waitCtx, stopWaiting := context.WithTimeout(ctx, 25*time.Millisecond)
	err := second.EnsureTemplate(waitCtx, "")
	stopWaiting()
	close(release)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("second manager did not wait for the template: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := second.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	var prepares []string
	for _, call := range rt.Calls() {
		if call == "create adf-template" || strings.Contains(call, "sh /tmp/adf-setup.sh") {
			prepares = append(prepares, call)
		}
	}
	setup := "exec adf-template flock /run/adf-provision.lock sh -c cat > /tmp/adf-setup.sh && sh /tmp/adf-setup.sh"
	if want := []string{"create adf-template", setup}; !reflect.DeepEqual(prepares, want) {
		t.Fatalf("template preparation = %q, want %q", prepares, want)
	}
}

func TestEnsureTemplateRestartsNonBranchableTemplate(t *testing.T) {
	rt := fleettest.New()
	rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "running", Branchable: false}
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Debian.Version), nil }
	if err := testManager(rt).EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if got := rt.Calls(); got[0] != "stop adf-template" || got[1] != "start adf-template branchable=true" {
		t.Fatalf("calls = %q", got)
	}
}

func TestValidateName(t *testing.T) {
	for _, ok := range []string{"a", "agent-7", "x1", "templates", "template-ubuntu", strings.Repeat("a", 40)} {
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

func TestValidateNewName(t *testing.T) {
	for _, ok := range []string{"a", "templates", "template1"} {
		if err := ValidateNewName(ok); err != nil {
			t.Errorf("%q should be valid: %v", ok, err)
		}
	}
	for _, bad := range []string{"template", "template-ubuntu", "Bad"} {
		if err := ValidateNewName(bad); !errors.Is(err, ErrInvalidName) {
			t.Errorf("%q should be invalid, got %v", bad, err)
		}
	}
}

func TestOldDesktopNamedLikeATemplateCanBeRemoved(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "template-ubuntu", "running")
	m := testManager(rt)
	if err := m.Delete(ctx, "template-ubuntu"); err != nil {
		t.Fatal(err)
	}
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatalf("after removing the desktop: %v", err)
	}
}

func TestLookupsNeverActOnATemplate(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	err := testManager(rt).Delete(ctx, "template-ubuntu")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if _, ok := rt.Machines[TemplateFor("ubuntu")]; !ok {
		t.Fatal("the template must not be deleted")
	}
}

func TestActionsNeverReachATemplateMachine(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	m := testManager(rt)
	if _, err := m.Exec(ctx, "template-ubuntu", "true"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Exec: %v", err)
	}
	if _, err := m.Computer("template-ubuntu").Screenshot(ctx); !errors.Is(err, ErrNotFound) {
		t.Errorf("Screenshot: %v", err)
	}
	if _, err := m.Stats(ctx, "template-ubuntu"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Stats: %v", err)
	}
	if _, err := m.Memory(ctx, "template-ubuntu"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Memory: %v", err)
	}
	if got := rt.Calls(); len(got) != 0 {
		t.Errorf("the runtime was called: %q", got)
	}
}

func TestRestoreRefusesATemplateName(t *testing.T) {
	_, err := testManager(fleettest.New()).Restore(ctx, "/s/a.checkpoint", "template-ubuntu")
	if !errors.Is(err, ErrInvalidName) {
		t.Fatalf("err = %v", err)
	}
}

func TestRestoreRemovesTheDesktopWhenLabellingFails(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, "ubuntu")
	rt.SetLabelsFunc = func(string, map[string]string) error { return errors.New("boom") }
	_, err := testManager(rt).Restore(ctx, "/s/u.checkpoint", "u")
	if err == nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := rt.Machines["adf-u"]; ok {
		t.Fatal("the half-restored desktop must be removed")
	}
}

func TestRestoreNamesAtMost40BytesOfAnUnknownOS(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, strings.Repeat("x", 100))
	_, err := testManager(rt).Restore(ctx, "/s/p.checkpoint", "p")
	if err == nil || strings.Contains(err.Error(), strings.Repeat("x", 41)) {
		t.Fatalf("err = %v", err)
	}
}

func TestEnsureTemplateNeedsRoomToStartAStoppedTemplate(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "stopped")
	m := testManager(rt)
	m.Host = func() (host.Stats, error) {
		return host.Stats{TotalMemBytes: 8 << 30, AvailableMemBytes: m.Limits.ReserveBytes + m.Limits.DesktopBytes*3/2}, nil
	}
	err := m.EnsureTemplate(ctx, "ubuntu")
	if !errors.Is(err, ErrNoCapacity) || !strings.Contains(err.Error(), "template") {
		t.Fatalf("err = %v, want ErrNoCapacity that mentions the template", err)
	}
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "start ") {
			t.Fatalf("a template was started despite the refusal: %q", rt.Calls())
		}
	}
	ubuntuTemplate(rt, "running")
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "u", OS: "ubuntu"}); err != nil {
		t.Fatalf("with the template running, room for one desktop is enough: %v", err)
	}
}

func TestWarmTemplateMissingTellsUserToInit(t *testing.T) {
	err := testManager(fleettest.New()).WarmTemplate(ctx, "")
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
	if err := testManager(rt).WarmTemplate(ctx, ""); err != nil {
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
	if err := m.WarmTemplate(ctx, ""); err == nil {
		t.Fatal("expected a timeout error")
	}
}

func TestCreateDesktopBranchesFromTemplate(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	if d != (Desktop{Name: "a", Machine: "adf-a", State: "running", OS: "debian"}) {
		t.Fatalf("desktop = %+v", d)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; last != "branch adf-template->adf-a adf.os=debian,adf.role=desktop" {
		t.Fatalf("last call = %q", last)
	}
}

func TestCreateDesktopRejectsBadAndDuplicateNames(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "Bad_Name"}); err == nil {
		t.Fatal("expected invalid name error")
	}
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err == nil || !strings.Contains(err.Error(), "already exists") {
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
	want := []Desktop{{Name: "a", Machine: "adf-a", State: "running", OS: "debian"}, {Name: "b", Machine: "adf-b", State: "stopped", OS: "debian"}}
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
			if _, err := m.CreateDesktop(ctx, CreateOptions{Name: fmt.Sprintf("d%d", i)}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); !errors.Is(err, ErrExists) {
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
	if err := testManager(rt).EnsureTemplate(pctx, ""); err != nil {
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
	_, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"})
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "b"}); !errors.Is(err, ErrNoCapacity) {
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
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Debian.Version), nil }
	m := testManager(rt)
	var asked string
	m.PrebuiltImage = func(_ context.Context, o image.OS, progress func(string)) (string, error) {
		asked = o.Name
		progress("downloading the desktop image: 50% of 300 MB")
		return "/cache/adf-desktop.tar.gz", nil
	}
	var msgs []string
	if err := m.EnsureTemplate(WithProgress(ctx, func(msg string) { msgs = append(msgs, msg) }), ""); err != nil {
		t.Fatal(err)
	}
	if asked != image.Default {
		t.Fatalf("asked for the %q image, want %q", asked, image.Default)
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
	m.PrebuiltImage = func(context.Context, image.OS, func(string)) (string, error) { return "", errors.New("404 Not Found") }
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if img := rt.Machines[TemplateName].Image; img != image.Debian.Base {
		t.Fatalf("template image = %q, want %q", img, image.Debian.Base)
	}
	provisioned := false
	for _, c := range rt.Calls() {
		if c == "exec adf-template flock /run/adf-provision.lock sh -c cat > /tmp/adf-setup.sh && sh /tmp/adf-setup.sh" {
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
	if err := testManager(rt).WarmTemplate(ctx, ""); err != nil {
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
	err := testManager(rt).WarmTemplate(ctx, "")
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
	want := []string{
		"exec adf-a sh -c cat > /etc/adf-meta.json.new && mv -f /etc/adf-meta.json.new /etc/adf-meta.json", // title and description
		"checkpoint adf-a to /s/a.checkpoint store=/s",
	}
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
	if d != (Desktop{Name: "b", Machine: "adf-b", State: "running", OS: "debian"}) {
		t.Fatalf("desktop = %+v", d)
	}
	want := []string{
		"restore adf-b from /s/a.checkpoint adf.role=desktop",
		"start adf-b branchable=false",
		"exec adf-b " + readOSCall,
		"exec adf-b " + readMetaCall,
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

// guestOS makes the guest's /etc/adf-os say name.
func guestOS(rt *fleettest.Fake, name string) {
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), "/etc/adf-os") {
			return []byte(name + "\n"), nil
		}
		return nil, nil
	}
}

func TestRestoreKeepsTheDesktopsOS(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, "ubuntu")
	d, err := testManager(rt).Restore(ctx, "/s/u.checkpoint", "u")
	if err != nil {
		t.Fatal(err)
	}
	if d.OS != "ubuntu" || rt.Machines["adf-u"].Labels[LabelOS] != "ubuntu" {
		t.Fatalf("desktop = %+v, labels = %v", d, rt.Machines["adf-u"].Labels)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; !strings.HasSuffix(last, "--class google-chrome") {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func TestRestoreOfAnUnknownOSRemovesTheDesktop(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, "plan9")
	_, err := testManager(rt).Restore(ctx, "/s/p.checkpoint", "p")
	if err == nil || !strings.Contains(err.Error(), "upgrade adf") {
		t.Fatalf("err = %v, want advice to upgrade adf", err)
	}
	if _, ok := rt.Machines["adf-p"]; ok {
		t.Fatal("the half-restored desktop must be removed")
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

// guestFiles makes Exec act on a tiny in-memory file system: "cat FILE" reads a file, and
// "sh -c echo VALUE > FILE" writes one. fail, when set, can fail a command line.
func guestFiles(rt *fleettest.Fake, files map[string]string, fail func(cmd string) error) {
	var mu sync.Mutex
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if fail != nil {
			if err := fail(strings.Join(argv, " ")); err != nil {
				return nil, err
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(argv) == 2 && argv[0] == "cat" {
			v, ok := files[argv[1]]
			if !ok {
				return nil, errors.New("cat: " + argv[1] + ": No such file or directory")
			}
			return []byte(v + "\n"), nil
		}
		if len(argv) == 3 && argv[0] == "sh" && strings.HasPrefix(argv[2], "echo ") {
			if v, file, ok := strings.Cut(strings.TrimPrefix(argv[2], "echo "), " > "); ok {
				files[file] = v
			}
		}
		return nil, nil
	}
}

func TestEnsureUbuntuTemplateFinishesItsPrebuiltImage(t *testing.T) {
	rt := fleettest.New()
	files := map[string]string{"/etc/adf-base-version": image.Ubuntu.Version} // as the Dockerfile leaves it
	guestFiles(rt, files, nil)
	m := testManager(rt)
	var asked string
	m.PrebuiltImage = func(_ context.Context, o image.OS, _ func(string)) (string, error) {
		asked = o.Name
		return "/cache/adf-desktop-ubuntu.tar.gz", nil
	}
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	tpl := rt.Machines["adf-template-ubuntu"]
	if asked != "ubuntu" || tpl == nil || tpl.Image != "/cache/adf-desktop-ubuntu.tar.gz" {
		t.Fatalf("asked %q, template %+v", asked, tpl)
	}
	if tpl.Labels[LabelRole] != RoleTemplate || tpl.Labels[LabelOS] != "ubuntu" || tpl.Labels[LabelUsed] == "" {
		t.Fatalf("template labels = %v", tpl.Labels)
	}
	want := []string{
		"create adf-template-ubuntu",
		"start adf-template-ubuntu branchable=true",
		"exec adf-template-ubuntu cat /etc/adf-image-version",
		"exec adf-template-ubuntu cat /etc/adf-base-version",
		"label adf-template-ubuntu adf.used=NOW", // re-stamped before the finish script
		"exec adf-template-ubuntu flock /run/adf-provision.lock sh -c cat > /tmp/adf-finish.sh && sh /tmp/adf-finish.sh",
		"exec adf-template-ubuntu cat /etc/adf-image-version", // another process may have finished meanwhile
		"label adf-template-ubuntu adf.used=NOW",
		"exec adf-template-ubuntu sh -c cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start",
		"exec adf-template-ubuntu sh -c " + image.Ubuntu.ResetBrowser,
		"exec adf-template-ubuntu sh -c echo " + image.Ubuntu.Version + " > /etc/adf-image-version",
		"exec adf-template-ubuntu sync",
	}
	got := rt.Calls()
	for i, c := range got {
		if strings.HasPrefix(c, "label adf-template-ubuntu adf.used=") {
			got[i] = "label adf-template-ubuntu adf.used=NOW"
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestEnsureTemplateRetriesOnlyWhatFailed(t *testing.T) {
	rt := fleettest.New()
	files := map[string]string{}
	finishFails := true
	guestFiles(rt, files, func(cmd string) error {
		if cmd == "flock /run/adf-provision.lock sh -c cat > /tmp/adf-finish.sh && sh /tmp/adf-finish.sh" && finishFails {
			return errors.New("exit status 100: could not resolve dl.google.com")
		}
		return nil
	})
	m := testManager(rt)
	if err := m.EnsureTemplate(ctx, "ubuntu"); err == nil || !strings.Contains(err.Error(), "dl.google.com") {
		t.Fatalf("err = %v, want the finish script's error", err)
	}
	if files["/etc/adf-base-version"] != image.Ubuntu.Version {
		t.Fatal("setup must be marked done before finish runs")
	}
	finishFails = false
	before := len(rt.Calls())
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	finished := false
	for _, c := range rt.Calls()[before:] {
		if strings.Contains(c, "adf-setup.sh") {
			t.Fatalf("setup ran again: %q", rt.Calls()[before:])
		}
		if c == "exec adf-template-ubuntu flock /run/adf-provision.lock sh -c cat > /tmp/adf-finish.sh && sh /tmp/adf-finish.sh" {
			finished = true
		}
	}
	if !finished {
		t.Fatalf("finish did not run again: %q", rt.Calls()[before:])
	}
	if files["/etc/adf-image-version"] != image.Ubuntu.Version {
		t.Fatal("the retry must finish the template")
	}
}

func TestEnsureTemplateRejectsUnknownOS(t *testing.T) {
	rt := fleettest.New()
	err := testManager(rt).EnsureTemplate(ctx, "windows")
	if !errors.Is(err, ErrUnknownOS) || !strings.Contains(err.Error(), "debian, ubuntu") {
		t.Fatalf("err = %v, want ErrUnknownOS listing the catalog", err)
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

func TestWarmTemplateMarksOtherTemplatesInUse(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	if err := testManager(rt).WarmTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if !strings.HasPrefix(got[0], "label adf-template-ubuntu adf.used=") {
		t.Fatalf("first call = %q, want the template marked in use", got[0])
	}
	if last := got[len(got)-1]; last != "exec adf-template-ubuntu env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome" {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func TestStartWaitsForTheDesktopsOwnBrowser(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: "stopped",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
	if err := testManager(rt).Start(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; last != "exec adf-u env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome" {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func ubuntuTemplate(rt *fleettest.Fake, state string) {
	name := TemplateFor("ubuntu")
	rt.Machines[name] = &smolvm.Machine{Name: name, State: state, Branchable: state == "running",
		Labels: map[string]string{LabelRole: RoleTemplate, LabelOS: "ubuntu", LabelUsed: "1"}}
}

func TestWarmTemplateHintsAtInitPerEntry(t *testing.T) {
	m := testManager(fleettest.New())
	if err := m.WarmTemplate(ctx, ""); err == nil || !strings.Contains(err.Error(), "run 'adf init' first") {
		t.Fatalf("default entry err = %v", err)
	}
	if err := m.WarmTemplate(ctx, "ubuntu"); err == nil || !strings.Contains(err.Error(), "run 'adf init --os ubuntu' first") {
		t.Fatalf("ubuntu err = %v", err)
	}
}

func TestTemplateForEmptyIsDefault(t *testing.T) {
	if TemplateFor("") != TemplateName {
		t.Fatalf("TemplateFor(\"\") = %q", TemplateFor(""))
	}
}

func TestWarmTemplateSurvivesFailedUsedLabel(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	rt.SetLabelsFunc = func(string, map[string]string) error { return errors.New("label store unavailable") }
	if err := testManager(rt).WarmTemplate(ctx, "ubuntu"); err != nil {
		t.Fatalf("a failed adf.used label must not block: %v", err)
	}
}

func TestTemplateNameTakenByADesktopIsRefused(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop}}
	m := testManager(rt)
	for name, call := range map[string]func() error{
		"ensure": func() error { return m.EnsureTemplate(ctx, "ubuntu") },
		"warm":   func() error { return m.WarmTemplate(ctx, "ubuntu") },
	} {
		err := call()
		if err == nil || !strings.Contains(err.Error(), "is not an adf template") {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	for _, c := range rt.Calls() {
		if !strings.HasPrefix(c, "list") && c != "" {
			t.Fatalf("touched the machine: %q", rt.Calls())
		}
	}
}

func TestBlockedUbuntuBuildDoesNotBlockDebian(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	release := make(chan struct{})
	entered := make(chan struct{})
	var once sync.Once
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if strings.Join(argv, " ") == "flock /run/adf-provision.lock sh -c cat > /tmp/adf-finish.sh && sh /tmp/adf-finish.sh" {
			once.Do(func() { close(entered) })
			<-release
		}
		if len(argv) > 0 && argv[0] == "cat" {
			return nil, errors.New("no such file")
		}
		return nil, nil
	}
	m := testManager(rt)
	done := make(chan error, 1)
	go func() { done <- m.EnsureTemplate(ctx, "ubuntu") }()
	<-entered
	warmed := make(chan error, 1)
	go func() { warmed <- m.WarmTemplate(ctx, "") }()
	select {
	case err := <-warmed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("warming the Debian template waited for the Ubuntu build")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStartResumesPausedDesktopAndWaitsForItsBrowser(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: "paused",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
	if err := testManager(rt).Start(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if rt.Machines["adf-u"].State != "running" {
		t.Fatal("desktop was not resumed")
	}
	if last := got[len(got)-1]; last != "exec adf-u env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome" {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func TestEnsureTemplateSkipsFinalStepsWhenAnotherProcessFinished(t *testing.T) {
	rt := fleettest.New()
	files := map[string]string{"/etc/adf-base-version": image.Ubuntu.Version}
	guestFiles(rt, files, func(cmd string) error {
		if strings.Contains(cmd, "adf-finish.sh") {
			files["/etc/adf-image-version"] = image.Ubuntu.Version // another process finished while we waited
		}
		return nil
	})
	if err := testManager(rt).EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "desktop-start") || strings.Contains(c, image.Ubuntu.ResetBrowser) ||
			strings.Contains(c, "> /etc/adf-image-version") || c == "exec adf-template-ubuntu sync" {
			t.Fatalf("ran a final step after another process finished: %q", c)
		}
	}
}

func TestCreateUbuntuDesktop(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "u", OS: "ubuntu"})
	if err != nil {
		t.Fatal(err)
	}
	if d != (Desktop{Name: "u", Machine: "adf-u", State: "running", OS: "ubuntu"}) {
		t.Fatalf("desktop = %+v", d)
	}
	got := rt.Calls()
	if !strings.HasPrefix(got[0], "label adf-template-ubuntu adf.used=") {
		t.Fatalf("first call = %q, want the template marked in use", got[0])
	}
	if last := got[len(got)-1]; last != "branch adf-template-ubuntu->adf-u adf.os=ubuntu,adf.role=desktop" {
		t.Fatalf("last call = %q", last)
	}
}

func TestCreateRejectsUnknownOS(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	_, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", OS: "windows"})
	if !errors.Is(err, ErrUnknownOS) {
		t.Fatalf("err = %v, want ErrUnknownOS", err)
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

func TestCreateNeedsRoomForAStoppedTemplate(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "stopped")
	m := testManager(rt)
	// Room for one desktop beyond the reserve, but not for the template as well.
	m.Host = func() (host.Stats, error) {
		return host.Stats{TotalMemBytes: 8 << 30, AvailableMemBytes: m.Limits.ReserveBytes + m.Limits.DesktopBytes*3/2}, nil
	}
	_, err := m.CreateDesktop(ctx, CreateOptions{Name: "u", OS: "ubuntu"})
	if !errors.Is(err, ErrNoCapacity) || !strings.Contains(err.Error(), "template") {
		t.Fatalf("err = %v, want ErrNoCapacity that mentions the template", err)
	}
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "start ") {
			t.Fatalf("a template was started despite the refusal: %q", rt.Calls())
		}
	}
	ubuntuTemplate(rt, "running")
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "u", OS: "ubuntu"}); err != nil {
		t.Fatalf("with the template running, room for one desktop is enough: %v", err)
	}
}

func TestListReportsEachDesktopsOS(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "old", "running") // made before the catalog: no adf.os label
	rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
	ds, err := testManager(rt).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range ds {
		got[d.Name] = d.OS
	}
	if got["old"] != "debian" || got["u"] != "ubuntu" {
		t.Fatalf("OS by desktop = %v", got)
	}
}

func TestTemplatesReportsEveryEntry(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	ts, err := testManager(rt).Templates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []TemplateStatus{{OS: "debian", State: "running"}, {OS: "ubuntu", State: "missing"}}
	if !reflect.DeepEqual(ts, want) {
		t.Fatalf("templates = %+v, want %+v", ts, want)
	}
	c, err := testManager(rt).Capacity(ctx)
	if err != nil || !reflect.DeepEqual(c.Templates, want) {
		t.Fatalf("capacity templates = %+v (err %v), want %+v", c.Templates, err, want)
	}
}

func TestStopIdleTemplates(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name     string
		used     string // adf.used label of the Ubuntu template; "" means none
		state    string
		idle     time.Duration
		wantStop bool
	}{
		{"idle", strconv.FormatInt(now.Add(-20*time.Minute).Unix(), 10), "running", 10 * time.Minute, true},
		{"recently used", strconv.FormatInt(now.Add(-time.Minute).Unix(), 10), "running", 10 * time.Minute, false},
		{"never marked", "", "running", 10 * time.Minute, true},
		{"already stopped", "1", "stopped", 10 * time.Minute, false},
		{"turned off", "1", "running", 0, false},
		{"unreadable label", "abc", "running", 10 * time.Minute, true},
		{"label in the future", strconv.FormatInt(now.Add(time.Hour).Unix(), 10), "running", 10 * time.Minute, true},
		{"exactly idle", strconv.FormatInt(now.Add(-10*time.Minute).Unix(), 10), "running", 10 * time.Minute, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rt := fleettest.New()
			rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "running", Branchable: true,
				Labels: map[string]string{LabelRole: RoleTemplate}} // the default template is never stopped
			ubuntuTemplate(rt, c.state)
			if c.used == "" {
				delete(rt.Machines["adf-template-ubuntu"].Labels, LabelUsed)
			} else {
				rt.Machines["adf-template-ubuntu"].Labels[LabelUsed] = c.used
			}
			stopped, err := testManager(rt).StopIdleTemplates(ctx, c.idle, now)
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := []string(nil)
			wantStopped := []string(nil)
			if c.wantStop {
				wantCalls, wantStopped = []string{"exec adf-template-ubuntu " + strings.Join(idleProbe(image.Ubuntu.Version), " "), "stop adf-template-ubuntu"}, []string{"ubuntu"}
			}
			if !reflect.DeepEqual(rt.Calls(), wantCalls) || !reflect.DeepEqual(stopped, wantStopped) {
				t.Fatalf("calls = %q, stopped = %q; want %q, %q", rt.Calls(), stopped, wantCalls, wantStopped)
			}
		})
	}
}

// idleProbe is the command StopIdleTemplates runs in the guest: it succeeds only if the
// provisioning lock is free and the image marker holds version.
func idleProbe(version string) []string {
	return []string{"flock", "-n", provisionLock, "sh", "-c", `test "$(cat /etc/adf-image-version 2>/dev/null)" = "$1"`, "sh", version}
}

func TestStopIdleTemplatesLeavesAnUnfinishedTemplate(t *testing.T) {
	for _, marker := range []string{"", "old-version"} {
		t.Run("marker "+marker, func(t *testing.T) {
			rt := fleettest.New()
			ubuntuTemplate(rt, "running")
			rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
				// Stand in for the guest shell: the probe passes only if the marker is current.
				if len(argv) == len(idleProbe("")) && argv[0] == "flock" && argv[1] == "-n" && marker != argv[len(argv)-1] {
					return nil, errors.New("exit status 1")
				}
				return nil, nil
			}
			stopped, err := testManager(rt).StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
			if err != nil || len(stopped) != 0 {
				t.Fatalf("stopped = %q, err = %v", stopped, err)
			}
			for _, c := range rt.Calls() {
				if strings.HasPrefix(c, "stop ") {
					t.Fatalf("an unfinished template was stopped: %q", rt.Calls())
				}
			}
		})
	}
}

func TestStopIdleTemplatesLeavesDesktopsAlone(t *testing.T) {
	rt := fleettest.New()
	// A desktop named template-ubuntu, made before such names were reserved.
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop}}
	stopped, err := testManager(rt).StopIdleTemplates(ctx, time.Minute, time.Now())
	if err != nil || len(stopped) != 0 || len(rt.Calls()) != 0 {
		t.Fatalf("stopped = %q, calls = %q, err = %v", stopped, rt.Calls(), err)
	}
}

func TestStopIdleTemplatesLeavesATemplateBeingBuilt(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	entered, release := make(chan struct{}), make(chan struct{})
	var inSetup atomic.Bool
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		switch {
		case len(argv) > 2 && argv[0] == "flock" && argv[1] == "-n":
			if inSetup.Load() {
				return nil, errors.New("lock held")
			}
		case len(argv) > 1 && argv[0] == "flock" && argv[1] == provisionLock && strings.Contains(strings.Join(argv, " "), "adf-setup.sh"):
			inSetup.Store(true)
			close(entered)
			<-release
			inSetup.Store(false)
		}
		return nil, nil
	}
	done := make(chan error, 1)
	go func() { done <- testManager(rt).EnsureTemplate(ctx, "ubuntu") }()
	<-entered
	stopped, err := testManager(rt).StopIdleTemplates(ctx, time.Minute, time.Now().Add(2*time.Minute))
	close(release)
	if berr := <-done; berr != nil {
		t.Fatal(berr)
	}
	if err != nil || len(stopped) != 0 {
		t.Fatalf("stopped = %q, err = %v", stopped, err)
	}
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "stop ") {
			t.Fatalf("a template being built was stopped: %q", rt.Calls())
		}
	}
}

func TestStopIdleTemplatesSkipsATemplateInUseInThisProcess(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	m := testManager(rt)
	lock := m.templateLock(TemplateFor("ubuntu"))
	lock.Lock()
	defer lock.Unlock()
	stopped, err := m.StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
	if err != nil || len(stopped) != 0 || len(rt.Calls()) != 0 {
		t.Fatalf("stopped = %q, calls = %q, err = %v", stopped, rt.Calls(), err)
	}
}

func TestStopIdleTemplatesStopFailure(t *testing.T) {
	t.Run("still running is logged", func(t *testing.T) {
		rt := fleettest.New()
		ubuntuTemplate(rt, "running")
		rt.StopFunc = func(string, bool) error { return errors.New("boom") }
		var log strings.Builder
		m := testManager(rt)
		m.Log = &log
		stopped, err := m.StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
		if err != nil || len(stopped) != 0 || !strings.Contains(log.String(), "could not stop the ubuntu template") {
			t.Fatalf("stopped = %q, err = %v, log = %q", stopped, err, log.String())
		}
		for _, c := range rt.Calls() {
			if strings.HasPrefix(c, "force-stop") {
				t.Fatalf("force stop used: %q", rt.Calls())
			}
		}
	})
	t.Run("stopped by someone else is quiet", func(t *testing.T) {
		rt := fleettest.New()
		ubuntuTemplate(rt, "running")
		rt.StopFunc = func(name string, _ bool) error {
			rt.Machines[name].State = "stopped" // another process got there first
			return errors.New("already stopped")
		}
		var log strings.Builder
		m := testManager(rt)
		m.Log = &log
		stopped, err := m.StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
		if err != nil || len(stopped) != 0 || strings.Contains(log.String(), "could not stop") {
			t.Fatalf("stopped = %q, err = %v, log = %q", stopped, err, log.String())
		}
	})
}

func TestStopIdleTemplatesLogsHowLongItWasIdle(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	now := time.Now()
	rt.Machines["adf-template-ubuntu"].Labels[LabelUsed] = strconv.FormatInt(now.Add(-20*time.Minute).Unix(), 10)
	var log strings.Builder
	m := testManager(rt)
	m.Log = &log
	if _, err := m.StopIdleTemplates(ctx, 10*time.Minute, now); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "idle for 20m") {
		t.Fatalf("log = %q", log.String())
	}
}

func TestTemplatesIgnoresADesktopAtATemplateName(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop}}
	ts, err := testManager(rt).Templates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range ts {
		if s.OS == "ubuntu" && s.State != "missing" {
			t.Fatalf("ubuntu = %+v, want missing", s)
		}
	}
}

func TestCreateDesktopCarriesOnWhenAnotherProcessStartedTheTemplate(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "stopped")
	rt.StartFunc = func(name string, _ bool) error {
		// Another adf process started the template at the same moment and won.
		rt.Machines[name].State, rt.Machines[name].Branchable = "running", true
		return errors.New("machine is already running")
	}
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", OS: "ubuntu"})
	if err != nil || d.OS != "ubuntu" {
		t.Fatalf("desktop = %+v, err = %v", d, err)
	}
}

func TestCreateDesktopFailsWhenTheTemplateDoesNotStart(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "stopped")
	rt.StartFunc = func(string, bool) error { return errors.New("boom") }
	if _, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", OS: "ubuntu"}); err == nil || !strings.Contains(err.Error(), "start template") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateDesktopWarmsAgainWhenTheTemplateStoppedMeanwhile(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	fails := 1
	rt.BranchFunc = func(o smolvm.BranchOpts) error {
		if fails > 0 {
			fails--
			rt.Machines[o.From].State = "stopped" // the idle loop of another process got in
			return errors.New("template is not running")
		}
		return nil
	}
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", OS: "ubuntu"})
	if err != nil || d.OS != "ubuntu" {
		t.Fatalf("desktop = %+v, err = %v", d, err)
	}
	if rt.Machines["adf-template-ubuntu"].State != "running" {
		t.Fatal("the template was not started again")
	}
	n := 0
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "branch ") {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("branch attempts = %d, want 2: %q", n, rt.Calls())
	}
}

func TestCreateDesktopDoesNotRetryWhenTheTemplateIsStillRunning(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	rt.BranchFunc = func(smolvm.BranchOpts) error { return errors.New("disk full") }
	if _, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", OS: "ubuntu"}); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v", err)
	}
	n := 0
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "branch ") {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("branch attempts = %d, want 1", n)
	}
}

func TestEnableBrowserControlRestoresTheNormalBrowserWhenTheScriptFails(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[0] == "sh" && argv[2] == image.Debian.BrowserControl {
			return nil, errors.New("exit status 1")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	calls := strings.Join(rt.Calls(), "\n")
	failed := strings.Index(calls, "exec adf-a sh -c "+image.Debian.BrowserControl)
	restored := strings.Index(calls, "exec adf-a sh -c "+image.Debian.NormalBrowser)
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if !strings.Contains(calls, "exec adf-a sh -c "+image.Debian.BrowserControl) {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if n := strings.Count(calls, "sh -c "+image.Debian.BrowserControl); n != 2 {
		t.Fatalf("%d script runs, want 2", n)
	}
}

func TestEnableBrowserControlNeedsARunningDesktop(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
		if name == "adf-a" && len(argv) == 3 && argv[2] == image.Debian.BrowserControl {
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
		if _, err := m.CreateDesktop(ctx, CreateOptions{Name: n}); err != nil {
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
		if len(argv) == 3 && argv[2] == image.Debian.BrowserControl {
			close(started)
			<-release
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
		case len(argv) == 3 && argv[2] == image.Debian.BrowserControl:
			cancel()
			return nil, context.Canceled
		case len(argv) == 3 && argv[2] == image.Debian.NormalBrowser:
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if !strings.Contains(calls, "sh -c "+image.Debian.NormalBrowser) {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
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
	if _, err := m.CreateDesktop(ctx, CreateOptions{Name: "a"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	if !strings.Contains(strings.Join(rt.Calls(), "\n"), "sh -c "+image.Debian.NormalBrowser) {
		t.Fatal("no restore after FreePort failed")
	}
}

func TestEnableBrowserControlSkipsPortsAnyMachineAlreadyPublishes(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	for _, n := range []string{"a", "b"} {
		if _, err := m.CreateDesktop(ctx, CreateOptions{Name: n}); err != nil {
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

func TestEnableBrowserControlRefusesAnOSWithoutIt(t *testing.T) {
	for _, state := range []string{"running", "stopped"} {
		rt := fleettest.New()
		rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: state,
			Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
		m := testManager(rt)
		m.FreePort = func() (int, error) { return 49152, nil }
		port, err := m.EnableBrowserControl(ctx, "u")
		want := `no browser control for desktop "u": ubuntu desktops do not offer it yet, only debian (Firefox)`
		if port != 0 || err == nil || err.Error() != want || !errors.Is(err, ErrNoBrowserControl) {
			t.Fatalf("%s: port = %d, err = %v, want %q", state, port, err, want)
		}
		if calls := rt.Calls(); len(calls) != 0 {
			t.Fatalf("%s: calls = %q, want none", state, calls)
		}
	}
}

func TestEnableBrowserControlRefusesAnUnknownOSLabel(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-x"] = &smolvm.Machine{Name: "adf-x", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "plan9"}}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	port, err := m.EnableBrowserControl(ctx, "x")
	if port != 0 || err == nil || !errors.Is(err, ErrNoBrowserControl) || !strings.Contains(err.Error(), "plan9") {
		t.Fatalf("port = %d, err = %v, want ErrNoBrowserControl naming plan9", port, err)
	}
	if calls := rt.Calls(); len(calls) != 0 {
		t.Fatalf("calls = %q, want none", calls)
	}
}

func TestEnableBrowserControlTreatsAMissingOSLabelAsDebian(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-x"] = &smolvm.Machine{Name: "adf-x", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop}}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.EnableBrowserControl(ctx, "x"); errors.Is(err, ErrNoBrowserControl) {
		t.Fatalf("an unlabeled desktop is Debian, got %v", err)
	}
}
