package fleet

import (
	"errors"
	"strings"
	"testing"
)

func TestCleanTitleTrimsAndAcceptsFreeText(t *testing.T) {
	for in, want := range map[string]string{
		"":                             "",
		"   ":                          "",
		"  Checkout test, user 2  ":    "Checkout test, user 2",
		"a=b, c=d":                     "a=b, c=d",
		"caf\u00e9 \U0001F600 \u00fc":  "caf\u00e9 \U0001F600 \u00fc",
		"line\n":                       "line", // trimmed, so it is a single line
		strings.Repeat("\u00e9", 80):   strings.Repeat("\u00e9", 80),
		`<img src=x onerror=alert(1)>`: `<img src=x onerror=alert(1)>`, // the console shows it as text
	} {
		got, err := CleanTitle(in)
		if err != nil || got != want {
			t.Errorf("CleanTitle(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestCleanTitleRefusesControlCharactersAndLongText(t *testing.T) {
	for _, in := range []string{
		"two\nlines", "tab\there", "carriage\rreturn", "nul\x00", "esc\x1b[31m", "del\x7f", "nel\u0085inside",
		"line\u2028separator", "para\u2029separator", "bad \xff utf8",
		strings.Repeat("a", 81), strings.Repeat("\u00e9", 81),
	} {
		if got, err := CleanTitle(in); !errors.Is(err, ErrInvalidText) {
			t.Errorf("CleanTitle(%q) = %q, %v; want ErrInvalidText", in, got, err)
		}
	}
	_, err := CleanTitle(strings.Repeat("a", 81))
	if err == nil || !strings.Contains(err.Error(), "title") || !strings.Contains(err.Error(), "80") {
		t.Fatalf("err = %v, want it to name the title and the limit", err)
	}
}

func TestCleanDescriptionAllowsMore(t *testing.T) {
	long := strings.Repeat("d", MaxDescription)
	if got, err := CleanDescription(" " + long + " "); err != nil || got != long {
		t.Fatalf("CleanDescription(300 characters) = %d characters, %v", len(got), err)
	}
	_, err := CleanDescription(long + "d")
	if !errors.Is(err, ErrInvalidText) || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "300") {
		t.Fatalf("err = %v, want ErrInvalidText naming the description and the limit", err)
	}
	if _, err := CleanDescription("a\tb"); !errors.Is(err, ErrInvalidText) {
		t.Fatalf("err = %v, want ErrInvalidText for a tab", err)
	}
}
