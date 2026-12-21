//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

var autoID = regexp.MustCompile(`^d-[0-9a-f]{8}$`)

// TestTitlesSurviveSaveAndRestore creates a desktop with no ID and a title, edits it, saves it,
// and restores it with no ID: smolvm checkpoints do not keep labels, so the title and
// description must come back from inside the desktop.
func TestTitlesSurviveSaveAndRestore(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	m := fleet.NewManager(smolvm.New(smolvmBin(t), runner.Exec{}), os.Stderr)
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}

	// Text smolvm must store verbatim: commas, "=", quotes, accents and emoji.
	d, err := m.CreateDesktop(ctx, fleet.CreateOptions{Title: "  Checkout test, user=2 \u00e9\U0001F600  ", Description: "first"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Delete(context.Background(), d.Name) })
	if !autoID.MatchString(d.Name) {
		t.Fatalf("created %q, want an automatic ID like d-7f3a2c1b", d.Name)
	}
	listed := func(name string) fleet.Desktop {
		t.Helper()
		ds, err := m.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range ds {
			if x.Name == name {
				return x
			}
		}
		t.Fatalf("desktop %s is not listed", name)
		return fleet.Desktop{}
	}
	if got := listed(d.Name); got.Title != "Checkout test, user=2 \u00e9\U0001F600" || got.Description != "first" {
		t.Fatalf("after create: title %q, description %q", got.Title, got.Description)
	}

	// Edit while paused: labels are host-side, so the desktop must stay paused. Shell syntax in
	// the description must stay text: Save passes it on stdin, never to a shell.
	if err := m.Pause(ctx, d.Name); err != nil {
		t.Fatal(err)
	}
	title := "Edited, v=2 \u00fc"
	description := `Pays with "4242", then $(touch /tmp/adf-pwned); touch /tmp/adf-pwned2 # done`
	if _, err := m.Edit(ctx, d.Name, fleet.EditOptions{Title: &title, Description: &description}); err != nil {
		t.Fatal(err)
	}
	if got := listed(d.Name); got.Title != title || got.Description != description || got.State != "paused" {
		t.Fatalf("after edit: %+v, want the new text and still paused", got)
	}

	// Save wakes the paused desktop, writes the text into it, checkpoints it and pauses it again.
	path := filepath.Join(t.TempDir(), "titled.checkpoint")
	if err := m.Save(ctx, d.Name, path, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, d.Name); err != nil {
		t.Fatal(err)
	}
	restored, err := m.Restore(ctx, path, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = m.Delete(context.Background(), restored.Name) })
	if !autoID.MatchString(restored.Name) {
		t.Fatalf("restored as %q, want an automatic ID", restored.Name)
	}
	if restored.Title != title || restored.Description != description {
		t.Fatalf("restored title %q, description %q; want %q and %q", restored.Title, restored.Description, title, description)
	}
	if got := listed(restored.Name); got.Title != title || got.Description != description {
		t.Fatalf("restored desktop lists title %q, description %q", got.Title, got.Description)
	}
	if out, err := m.Exec(ctx, restored.Name, "sh", "-c", "ls /tmp/adf-pwned /tmp/adf-pwned2 2>/dev/null || true"); err != nil || len(out) != 0 {
		t.Fatalf("the description ran as a command: %q, %v", out, err)
	}

	// The longest text allowed: smolvm counts a label value's characters, not its bytes, so 80
	// emoji (320 bytes) and 255 characters of mixed text (over 500 bytes) both fit.
	longTitle := strings.Repeat("\U0001F600", fleet.MaxTitle)
	longDescription := strings.Repeat("\u00e9", 200) + strings.Repeat("a", fleet.MaxDescription-201) + "\U0001F600"
	if n := utf8.RuneCountInString(longDescription); n != fleet.MaxDescription {
		t.Fatalf("the long description has %d characters, want %d", n, fleet.MaxDescription)
	}
	if _, err := m.Edit(ctx, restored.Name, fleet.EditOptions{Title: &longTitle, Description: &longDescription}); err != nil {
		t.Fatal(err)
	}
	if got := listed(restored.Name); got.Title != longTitle || got.Description != longDescription {
		t.Fatalf("after the longest edit: title %q, description %q", got.Title, got.Description)
	}

	// Clearing both removes both labels in one smolvm call.
	empty := ""
	if _, err := m.Edit(ctx, restored.Name, fleet.EditOptions{Title: &empty, Description: &empty}); err != nil {
		t.Fatal(err)
	}
	if got := listed(restored.Name); got.Title != "" || got.Description != "" {
		t.Fatalf("after clearing: title %q, description %q", got.Title, got.Description)
	}
}
