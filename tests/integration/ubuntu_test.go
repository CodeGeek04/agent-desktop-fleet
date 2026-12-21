//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// TestUbuntuDesktop builds the Ubuntu template from ubuntu:26.04 (Setup and Finish, so Chrome
// is installed here) unless it exists, then checks an Ubuntu desktop next to a Debian one.
func TestUbuntuDesktop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	m := fleet.NewManager(smolvm.New(smolvmBin(t), runner.Exec{}), os.Stderr)
	names := []string{"it-u", "it-u2", "it-u3", "it-d"}
	for _, n := range names {
		_ = m.Delete(ctx, n) // leftovers from an earlier failed run
		t.Cleanup(func() { _ = m.Delete(context.Background(), n) })
	}

	begin := time.Now()
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	t.Logf("ubuntu template ready in %s", time.Since(begin))
	begin = time.Now()
	if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: "it-u", OS: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("created ubuntu desktop in %s", time.Since(begin))
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: "it-d"}); err != nil {
		t.Fatal(err)
	}

	ds, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	osOf := map[string]string{}
	for _, d := range ds {
		osOf[d.Name] = d.OS
	}
	if osOf["it-u"] != "ubuntu" || osOf["it-d"] != "debian" {
		t.Fatalf("OS by desktop = %v", osOf)
	}

	// Chrome is up, runs as adf (so its sandbox works), and takes typing.
	if _, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "search", "--onlyvisible", "--class", "google-chrome"); err != nil {
		t.Fatalf("no Chrome window: %v", err)
	}
	if out, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "getactivewindow", "getwindowname"); err != nil || !strings.Contains(string(out), "Google Chrome") {
		t.Fatalf("Chrome does not have the keyboard: active window %q, err %v", out, err)
	}
	out, err := m.Exec(ctx, "it-u", "ps", "-o", "user=", "-C", "chrome")
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("ps: %v %q", err, out)
	}
	for _, user := range strings.Fields(string(out)) {
		if user != "adf" {
			t.Fatalf("a chrome process runs as %q, want adf", user)
		}
	}
	c := m.Computer("it-u")
	if err := c.Key(ctx, "ctrl+l"); err != nil {
		t.Fatal(err)
	}
	if err := c.Type(ctx, "adf ubuntu check"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second) // let Chrome paint the typed text before the screenshot
	png, err := c.Screenshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(os.TempDir(), "adf-ubuntu-check.png")
	if err := os.WriteFile(shot, png, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("screenshot for a person to check (typed text in the address bar, no warning bars): %s", shot)

	// Pause and resume.
	if err := m.Pause(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}

	// Stop and start. The desktop has another hostname than the template its Chrome profile came
	// from, so this checks that Chrome's stale profile lock does not keep it from starting.
	if err := m.Stop(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "it-u"); err != nil {
		t.Fatalf("Chrome did not come back after a stop and start: %v", err)
	}
	if out, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "getactivewindow", "getwindowname"); err != nil || !strings.Contains(string(out), "Google Chrome") {
		t.Fatalf("after a restart Chrome does not have the keyboard: active window %q, err %v", out, err)
	}

	// Save, delete and restore keep the OS.
	path := filepath.Join(t.TempDir(), "it-u.checkpoint")
	if err := m.Save(ctx, "it-u", path, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	d, err := m.Restore(ctx, path, "it-u")
	if err != nil {
		t.Fatal(err)
	}
	if d.OS != "ubuntu" {
		t.Fatalf("restored desktop OS = %q, want ubuntu", d.OS)
	}

	// An idle Ubuntu template stops; its desktops keep running; the next create starts it again.
	if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: "it-u2", OS: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	stopped, err := m.StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
	if err != nil || len(stopped) != 1 || stopped[0] != "ubuntu" {
		t.Fatalf("stopped = %q, err = %v", stopped, err)
	}
	if _, err := m.Computer("it-u2").Screenshot(ctx); err != nil {
		t.Fatalf("a desktop must keep running after its template stops: %v", err)
	}
	// With its template stopped, a desktop can still be paused and started, and stopped and started.
	if err := m.Pause(ctx, "it-u2"); err != nil {
		t.Fatalf("pause with the template stopped: %v", err)
	}
	if err := m.Start(ctx, "it-u2"); err != nil {
		t.Fatalf("start after a pause with the template stopped: %v", err)
	}
	if err := m.Stop(ctx, "it-u2"); err != nil {
		t.Fatalf("stop with the template stopped: %v", err)
	}
	if err := m.Start(ctx, "it-u2"); err != nil {
		t.Fatalf("start after a stop with the template stopped: %v", err)
	}
	if _, err := m.Computer("it-u2").Screenshot(ctx); err != nil {
		t.Fatalf("screenshot after pause/start and stop/start with the template stopped: %v", err)
	}
	begin = time.Now()
	if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: "it-u3", OS: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	t.Logf("created an ubuntu desktop from a stopped template in %s", time.Since(begin))
}
