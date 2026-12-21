package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// A desktop's title and description are free text that people and agents give it, kept as
// labels on its machine. The name stays the desktop's ID: the fixed handle tools use. Titles
// may repeat across desktops. smolvm refuses a label value of more than 255 characters, which
// it counts as Unicode code points like Go's runes, so both limits fit whatever the text.
const (
	LabelTitle       = "adf.title"
	LabelDescription = "adf.description"
	MaxTitle         = 80  // characters (runes) in a title
	MaxDescription   = 255 // characters (runes) in a description
)

// Errors callers can test with errors.Is.
var (
	// ErrInvalidText marks a title or description that is not a single line of text within its limit.
	ErrInvalidText = errors.New("invalid text")
	// ErrNoChange marks an edit that names nothing to change.
	ErrNoChange = errors.New("nothing to change: give a title, a description or both")
)

// CleanTitle trims a title and checks it: a single line with no character RefusedInText
// refuses, and at most MaxTitle characters. An empty result means no title.
func CleanTitle(s string) (string, error) { return cleanText("title", s, MaxTitle) }

// CleanDescription trims a description and checks it like CleanTitle, with MaxDescription
// characters at most.
func CleanDescription(s string) (string, error) { return cleanText("description", s, MaxDescription) }

// RefusedInText reports whether r may not appear in a title or description: a control
// character, a line or paragraph separator, or an invisible format character (Unicode category
// Cf). Format characters include the direction marks and overrides that make text read
// differently from what it holds, zero-width spaces, and the tag characters that can hide text
// from people but not from agents. The zero-width joiner and non-joiner stay: emoji such as
// families need the joiner, and Persian and Indic scripts need both.
func RefusedInText(r rune) bool { return lineBreaking(r) || invisibleFormat(r) }

func lineBreaking(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) }

func invisibleFormat(r rune) bool {
	return unicode.Is(unicode.Cf, r) && r != '\u200D' && r != '\u200C'
}

func cleanText(what, s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: the %s is not valid UTF-8", ErrInvalidText, what)
	}
	for _, r := range s {
		if lineBreaking(r) {
			return "", fmt.Errorf("%w: the %s must be a single line without tabs or other control characters", ErrInvalidText, what)
		}
		if invisibleFormat(r) {
			return "", fmt.Errorf("%w: the %s must not hold invisible formatting characters such as direction marks or zero-width spaces (found %U)", ErrInvalidText, what, r)
		}
	}
	if n := utf8.RuneCountInString(s); n > limit {
		return "", fmt.Errorf("%w: the %s has %d characters; use at most %d", ErrInvalidText, what, n, limit)
	}
	return s, nil
}

// EditOptions changes a desktop's title and description. A nil field stays as it is, and an
// empty string clears it.
type EditOptions struct {
	Title       *string
	Description *string
}

// Summary describes an edit for the activity log, such as `title "Shop", description cleared`.
// Only the start of a long title is kept, and never the description, which can be long.
func (e EditOptions) Summary() string {
	var parts []string
	if e.Title != nil {
		t := strings.TrimSpace(*e.Title)
		if r := []rune(t); len(r) > 40 {
			t = string(r[:40]) + "..."
		}
		if t == "" {
			parts = append(parts, "title cleared")
		} else {
			parts = append(parts, "title "+strconv.Quote(t))
		}
	}
	if e.Description != nil {
		if strings.TrimSpace(*e.Description) == "" {
			parts = append(parts, "description cleared")
		} else {
			parts = append(parts, "description set")
		}
	}
	return strings.Join(parts, ", ")
}

// Edit changes a desktop's title and description, and returns the desktop as it is afterwards.
// They are labels on its machine, so this works in any state and never wakes the desktop. The
// text is checked before anything else, and templates are refused like missing desktops.
func (m *Manager) Edit(ctx context.Context, name string, e EditOptions) (Desktop, error) {
	if e.Title == nil && e.Description == nil {
		return Desktop{}, ErrNoChange
	}
	type change struct{ label, value string }
	var changes []change
	if e.Title != nil {
		v, err := CleanTitle(*e.Title)
		if err != nil {
			return Desktop{}, err
		}
		changes = append(changes, change{LabelTitle, v})
	}
	if e.Description != nil {
		v, err := CleanDescription(*e.Description)
		if err != nil {
			return Desktop{}, err
		}
		changes = append(changes, change{LabelDescription, v})
	}
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return Desktop{}, err
	}
	set := map[string]string{}
	var remove []string
	labels := make(map[string]string, len(mc.Labels)+len(changes))
	for k, v := range mc.Labels {
		labels[k] = v
	}
	for _, c := range changes {
		cur, has := mc.Labels[c.label]
		switch {
		case c.value == "" && has:
			remove = append(remove, c.label)
			delete(labels, c.label)
		case c.value != "" && c.value != cur:
			set[c.label] = c.value
			labels[c.label] = c.value
		}
	}
	// One smolvm command for both, so a failure cannot leave the edit half made.
	if err := m.RT.UpdateLabels(ctx, mc.Name, set, remove); err != nil {
		return Desktop{}, fmt.Errorf("edit %q: %w", name, err)
	}
	mc.Labels = labels
	return desktopOf(*mc), nil
}

// metaFile holds a desktop's title and description inside it while it is saved: smolvm
// checkpoints do not keep labels, so Save writes the file and Restore reads it back, as
// /etc/adf-os does for the OS. It is JSON, such as {"title":"Shop","description":"..."}.
const metaFile = "/etc/adf-meta.json"

// maxMetaRead caps what Restore reads of metaFile. The guest controls the file; anything Save
// writes is a few KB at most.
const maxMetaRead = 16 << 10

type guestMeta struct {
	Title       string `json:"title,omitempty"`
	Description string `json:"description,omitempty"`
}

// saveMeta puts a desktop's title and description inside it just before Save checkpoints it:
// smolvm checkpoints do not keep labels. A failure here must not cost the person the save
// itself, so it only warns. When the write fails, the old file goes, so the copy restores with
// no title rather than with one cleared or changed since an earlier restore.
func (m *Manager) saveMeta(ctx context.Context, name string, mc smolvm.Machine) {
	werr := m.writeMeta(ctx, mc)
	if werr == nil {
		return
	}
	if _, rerr := m.RT.Exec(ctx, mc.Name, nil, "rm", "-f", metaFile); rerr != nil {
		m.logf(ctx, "could not write the title and description into desktop %q (%v) or remove the old ones (%v); an older title may come back when the copy is restored", name, werr, rerr)
		return
	}
	m.logf(ctx, "could not write the title and description into desktop %q (%v); the copy will restore without them", name, werr)
}

// writeMeta writes a desktop's title and description into it. The text goes in on stdin, never
// into the shell command line. It writes an empty record too, so an older title in the file
// cannot come back; the file is replaced whole, so a failed write leaves the old one as it was.
func (m *Manager) writeMeta(ctx context.Context, mc smolvm.Machine) error {
	b, err := json.Marshal(guestMeta{Title: mc.Labels[LabelTitle], Description: mc.Labels[LabelDescription]})
	if err != nil {
		return err
	}
	_, err = m.RT.Exec(ctx, mc.Name, bytes.NewReader(b), "sh", "-c", "cat > "+metaFile+".new && mv -f "+metaFile+".new "+metaFile)
	return err
}

// guestReadTimeout bounds each read of a file inside a restored desktop.
const guestReadTimeout = 10 * time.Second

// readGuestFile reads at most limit bytes of the regular file path inside machine. A missing
// file reads as empty. The guest controls the file and the tools that read it, so this gives
// up after guestReadTimeout, never reads a device or a pipe, and refuses more than limit bytes
// rather than trusting them. path is one of this package's constants, never user text.
func (m *Manager) readGuestFile(ctx context.Context, machine, path string, limit int) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, guestReadTimeout)
	defer cancel()
	out, err := m.RT.Exec(ctx, machine, nil, "sh", "-c", fmt.Sprintf("[ -f %[1]s ] && head -c %[2]d %[1]s || true", path, limit))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if len(out) > limit {
		return nil, fmt.Errorf("read %s: it gave more than the %d bytes asked for", path, limit)
	}
	return out, nil
}

// restoredMeta reads the title and description Save wrote into a restored desktop. A copy from
// an older adf has no file, and the guest could have written anything, so it never fails: what
// cannot be read is dropped, text that is too long is cut, and text that is not one line is dropped.
func (m *Manager) restoredMeta(ctx context.Context, name, machine string) guestMeta {
	out, err := m.readGuestFile(ctx, machine, metaFile, maxMetaRead)
	if err != nil {
		m.logf(ctx, "could not read the title and description of %q (%v); restoring it without them", name, err)
		return guestMeta{}
	}
	if len(bytes.TrimSpace(out)) == 0 {
		return guestMeta{} // saved by an adf without titles
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(out, &fields); err != nil {
		m.logf(ctx, "the title and description saved in %q are unreadable; restoring it without them", name)
		return guestMeta{}
	}
	text := func(key string, limit int) string {
		var s string
		if json.Unmarshal(fields[key], &s) != nil {
			return ""
		}
		return salvage(s, limit)
	}
	return guestMeta{Title: text("title", MaxTitle), Description: text("description", MaxDescription)}
}

// shown makes a title or description label safe to show to people and agents. adf only stores
// text that follows the rules, but smolvm's own CLI stores any label, so characters a title may
// not hold become spaces and text longer than limit characters is cut.
func shown(s string, limit int) string {
	s = strings.ToValidUTF8(s, " ")
	s = strings.Map(func(r rune) rune {
		if RefusedInText(r) {
			return ' '
		}
		return r
	}, s)
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	return s
}

// salvage makes text read from a guest fit the rules: it is cut to limit characters, and
// dropped when it is still not a single line of valid text.
func salvage(s string, limit int) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit]))
	}
	clean, err := cleanText("text", s, limit)
	if err != nil {
		return ""
	}
	return clean
}
