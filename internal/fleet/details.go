package fleet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A desktop's title and description are free text that people and agents give it, kept as
// labels on its machine. The name stays the desktop's ID: the fixed handle tools use. Titles
// may repeat across desktops.
const (
	LabelTitle       = "adf.title"
	LabelDescription = "adf.description"
	MaxTitle         = 80  // characters (runes) in a title
	MaxDescription   = 300 // characters (runes) in a description
)

// Errors callers can test with errors.Is.
var (
	// ErrInvalidText marks a title or description that is not a single line of text within its limit.
	ErrInvalidText = errors.New("invalid text")
	// ErrNoChange marks an edit that names nothing to change.
	ErrNoChange = errors.New("nothing to change: give a title, a description or both")
)

// CleanTitle trims a title and checks it: a single line without control characters, and at
// most MaxTitle characters. An empty result means no title.
func CleanTitle(s string) (string, error) { return cleanText("title", s, MaxTitle) }

// CleanDescription trims a description and checks it like CleanTitle, with MaxDescription
// characters at most.
func CleanDescription(s string) (string, error) { return cleanText("description", s, MaxDescription) }

func cleanText(what, s string, limit int) (string, error) {
	s = strings.TrimSpace(s)
	if !utf8.ValidString(s) {
		return "", fmt.Errorf("%w: the %s is not valid UTF-8", ErrInvalidText, what)
	}
	for _, r := range s {
		if unicode.IsControl(r) || unicode.In(r, unicode.Zl, unicode.Zp) {
			return "", fmt.Errorf("%w: the %s must be a single line without tabs or other control characters", ErrInvalidText, what)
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
	if err := m.RT.SetLabels(ctx, mc.Name, set); err != nil {
		return Desktop{}, fmt.Errorf("edit %q: %w", name, err)
	}
	if err := m.RT.RemoveLabels(ctx, mc.Name, remove); err != nil {
		return Desktop{}, fmt.Errorf("edit %q: %w", name, err)
	}
	mc.Labels = labels
	return desktopOf(*mc), nil
}
