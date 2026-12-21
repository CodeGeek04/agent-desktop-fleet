package fleet

import (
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

// ErrInvalidText marks a title or description that is not a single line of text within its limit.
var ErrInvalidText = errors.New("invalid text")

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
