//go:build integration

// Package integration runs the fleet against a real smolvm install.
// Run: go test -tags integration -timeout 20m ./tests/integration/ -v
package integration

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

func smolvmBin(t *testing.T) string {
	if p, err := exec.LookPath("smolvm"); err == nil {
		return p
	}
	home, _ := os.UserHomeDir()
	p := filepath.Join(home, ".smolvm", "smolvm")
	if _, err := os.Stat(p); err != nil {
		t.Skip("smolvm not installed")
	}
	return p
}

func TestFleetEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	m := fleet.NewManager(smolvm.New(smolvmBin(t), runner.Exec{}), os.Stderr)

	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.WarmTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}

	names := []string{"it-a", "it-b"}
	for _, n := range names {
		_ = m.Delete(ctx, n) // leftovers from an earlier failed run
		start := time.Now()
		if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: n}); err != nil {
			t.Fatal(err)
		}
		t.Logf("created %s in %s", n, time.Since(start))
		t.Cleanup(func() { _ = m.Delete(context.Background(), n) })
	}

	ds, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, d := range ds {
		found[d.Name] = d.State == "running"
	}
	for _, n := range names {
		if !found[n] {
			t.Fatalf("desktop %s missing or not running in %+v", n, ds)
		}
	}

	a, b := m.Computer("it-a"), m.Computer("it-b")
	if err := a.Key(ctx, "ctrl+l"); err != nil {
		t.Fatal(err)
	}
	if err := a.Type(ctx, "about:robots"); err != nil {
		t.Fatal(err)
	}
	if err := a.Key(ctx, "Return"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second)

	shotA, err := a.Screenshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	shotB, err := b.Screenshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(shotA) < 1000 || len(shotB) < 1000 {
		t.Fatalf("screenshots too small: %d and %d bytes", len(shotA), len(shotB))
	}
	if bytes.Equal(shotA, shotB) {
		t.Fatal("typing into it-a should make its screen differ from it-b")
	}
	out := filepath.Join(t.TempDir(), "it-a.png")
	if err := os.WriteFile(out, shotA, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("screenshot of it-a written to %s", out)
}

// TestPauseSaveAndRestore checks that a desktop's memory survives a pause and resume, and a
// save, delete and restore.
func TestPauseSaveAndRestore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	m := fleet.NewManager(smolvm.New(smolvmBin(t), runner.Exec{}), os.Stderr)
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"it-save", "it-restored"} {
		_ = m.Delete(ctx, n)
		t.Cleanup(func() { _ = m.Delete(context.Background(), n) })
	}
	if _, err := m.CreateDesktop(ctx, fleet.CreateOptions{Name: "it-save"}); err != nil {
		t.Fatal(err)
	}
	// /dev/shm lives in memory only, so the marker comes back only if memory does.
	if _, err := m.Exec(ctx, "it-save", "sh", "-c", "echo kept-in-memory > /dev/shm/marker"); err != nil {
		t.Fatal(err)
	}
	marker := func(name string) string {
		t.Helper()
		out, err := m.Exec(ctx, name, "cat", "/dev/shm/marker")
		if err != nil {
			t.Fatalf("read marker in %s: %v", name, err)
		}
		return strings.TrimSpace(string(out))
	}

	if err := m.Pause(ctx, "it-save"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "it-save"); err != nil {
		t.Fatal(err)
	}
	if got := marker("it-save"); got != "kept-in-memory" {
		t.Fatalf("after pause and resume: marker = %q", got)
	}

	path := filepath.Join(t.TempDir(), "it-save.checkpoint")
	if err := m.Save(ctx, "it-save", path, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, "it-save"); err != nil {
		t.Fatal(err)
	}
	restored, err := m.Restore(ctx, path, "it-restored")
	if err != nil {
		t.Fatal(err)
	}
	if restored.OS != "debian" {
		t.Fatalf("restored desktop's OS = %q, want debian", restored.OS)
	}
	if got := marker("it-restored"); got != "kept-in-memory" {
		t.Fatalf("after save and restore: marker = %q", got)
	}
	shot, err := m.Computer("it-restored").Screenshot(ctx)
	if err != nil || len(shot) < 1000 {
		t.Fatalf("screenshot of the restored desktop: %d bytes, %v", len(shot), err)
	}
}
