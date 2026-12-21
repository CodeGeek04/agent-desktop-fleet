package main

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

func TestLimitsFromEnv(t *testing.T) {
	t.Setenv("ADF_RESERVE_MB", "1024")
	t.Setenv("ADF_DESKTOP_MB", "768")
	t.Setenv("ADF_MAX_DESKTOPS", "12")
	l, err := limitsFromEnv(fleet.DefaultLimits())
	if err != nil {
		t.Fatal(err)
	}
	if l.ReserveBytes != 1024<<20 || l.DesktopBytes != 768<<20 || l.MaxRunning != 12 {
		t.Fatalf("limits = %+v", l)
	}
	t.Setenv("ADF_MAX_DESKTOPS", "lots")
	if _, err := limitsFromEnv(fleet.DefaultLimits()); err == nil {
		t.Fatal("expected an error for a non-number")
	}
	t.Setenv("ADF_MAX_DESKTOPS", "")
	t.Setenv("ADF_DESKTOP_MB", "0")
	if _, err := limitsFromEnv(fleet.DefaultLimits()); err == nil {
		t.Fatal("expected an error for a zero desktop budget")
	}
}

func TestIdleFromEnv(t *testing.T) {
	if d, err := idleFromEnv(); err != nil || d != 10*time.Minute {
		t.Fatalf("default = %v, %v", d, err)
	}
	t.Setenv("ADF_IDLE_PAUSE", "0")
	if d, _ := idleFromEnv(); d != 0 {
		t.Fatalf("0 = %v", d)
	}
	t.Setenv("ADF_IDLE_PAUSE", "45s")
	if d, _ := idleFromEnv(); d != 45*time.Second {
		t.Fatalf("45s = %v", d)
	}
	t.Setenv("ADF_IDLE_PAUSE", "soon")
	if _, err := idleFromEnv(); err == nil {
		t.Fatal("expected an error")
	}
}

func TestParseSmolvmVersion(t *testing.T) {
	cases := map[string][3]int{"smolvm 1.41.4\n": {1, 41, 4}, "smolvm v1.38.0-rc1": {1, 38, 0}, "1.37.7": {1, 37, 7}}
	for in, want := range cases {
		if got, ok := parseSmolvmVersion(in); !ok || got != want {
			t.Errorf("%q = %v %v, want %v", in, got, ok, want)
		}
	}
	for _, bad := range []string{"", "smolvm", "smolvm 1.38", "smolvm x.y.z"} {
		if _, ok := parseSmolvmVersion(bad); ok {
			t.Errorf("%q parsed, want failure", bad)
		}
	}
}

func TestPauseUnsupported(t *testing.T) {
	version := func(v string, err error) func() (string, error) {
		return func() (string, error) { return v, err }
	}
	t.Setenv("ADF_PAUSE", "")
	if got := pauseUnsupported("darwin", version("", errors.New("never asked"))); got != "" {
		t.Errorf("macOS: %q, want pausing on", got)
	}
	if got := pauseUnsupported("linux", version("smolvm 1.38.0", nil)); got != "" {
		t.Errorf("Linux 1.38: %q, want pausing on", got)
	}
	if got := pauseUnsupported("linux", version("smolvm 1.41.4", nil)); got != "" {
		t.Errorf("Linux 1.41: %q, want pausing on", got)
	}
	if got := pauseUnsupported("linux", version("smolvm 1.37.7", nil)); !strings.Contains(got, "1.37.7") || !strings.Contains(got, "install.sh") {
		t.Errorf("Linux 1.37: %q, want the version and how to upgrade", got)
	}
	if got := pauseUnsupported("linux", version("", errors.New("boom"))); got == "" {
		t.Error("an unreadable version must keep pausing off")
	}
	t.Setenv("ADF_PAUSE", "1")
	if got := pauseUnsupported("linux", version("smolvm 1.37.7", nil)); got != "" {
		t.Errorf("ADF_PAUSE=1: %q, want pausing forced on", got)
	}
}

func TestIdleTickStopsIdleTemplatesWithoutAnActivityLog(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelUsed: "1"}}
	rt.Machines["adf-work"] = &smolvm.Machine{Name: "adf-work", State: "running",
		Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	idleTick(context.Background(), fleet.NewManager(rt, nil), "", 10*time.Minute, time.Now())
	if got := rt.Machines["adf-template-ubuntu"].State; got != "stopped" {
		t.Fatalf("template state = %q, want stopped", got)
	}
	if got := rt.Machines["adf-work"].State; got != "running" {
		t.Fatalf("desktop state = %q, want running", got)
	}
}

func TestIdleTickStopsTheTemplateButNeverPausesABrowserControlDesktop(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelUsed: "1"}}
	rt.Machines["adf-bc"] = &smolvm.Machine{Name: "adf-bc", State: "running", CreatedAt: time.Now().Add(-time.Hour).Unix(),
		Labels:       map[string]string{fleet.LabelRole: fleet.RoleDesktop, fleet.LabelOS: "debian"},
		PortMappings: []smolvm.PortMapping{{Host: 49152, Guest: image.BrowserPort, Protocol: "tcp"}}}
	logPath := filepath.Join(t.TempDir(), "none.jsonl")
	idleTick(context.Background(), fleet.NewManager(rt, nil), logPath, 10*time.Minute, time.Now())
	if got := rt.Machines["adf-template-ubuntu"].State; got != "stopped" {
		t.Fatalf("template state = %q, want stopped", got)
	}
	if got := rt.Machines["adf-bc"].State; got != "running" {
		t.Fatalf("desktop state = %q, want running", got)
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "pause") {
			t.Fatalf("a browser control desktop was paused: %q", rt.Calls())
		}
	}
}

func TestIdleTickJudgesTemplatesAtTheTimeOfTheCheck(t *testing.T) {
	now := time.Now().Truncate(time.Second)
	rt := fleettest.New()
	// Stamped just past the one minute of clock skew fleet believes, relative to the now
	// passed in; a create that happened while the pause pass was running.
	stamp := now.Add(time.Minute + time.Second).Unix()
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelUsed: strconv.FormatInt(stamp, 10)}}
	first := true
	rt.ListFunc = func() error {
		if first { // the pause pass is slow
			first = false
			time.Sleep(1200 * time.Millisecond)
		}
		return nil
	}
	idleTick(context.Background(), fleet.NewManager(rt, nil), filepath.Join(t.TempDir(), "none.jsonl"), 10*time.Minute, now)
	if got := rt.Machines["adf-template-ubuntu"].State; got != "running" {
		t.Fatalf("template state = %q, want running (it was used during the pause pass)", got)
	}
}
