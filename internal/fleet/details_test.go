package fleet

import (
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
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

// fixedIDs makes newID return ids in turn, then the last one forever.
func fixedIDs(t *testing.T, ids ...string) {
	t.Helper()
	prev := newID
	t.Cleanup(func() { newID = prev })
	i := 0
	newID = func() string {
		id := ids[min(i, len(ids)-1)]
		i++
		return id
	}
}

func TestCreateDesktopWithoutANamePicksAnID(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^d-[0-9a-f]{8}$`).MatchString(d.Name) || d.Machine != DesktopPrefix+d.Name {
		t.Fatalf("desktop = %+v, want an ID like d-7f3a2c1b", d)
	}
	if _, ok := rt.Machines[d.Machine]; !ok {
		t.Fatalf("machine %s was not created", d.Machine)
	}
	if err := ValidateNewName(d.Name); err != nil {
		t.Fatalf("the picked ID is not a valid name: %v", err)
	}
}

func TestCreateDesktopRetriesATakenID(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	desktopIn(rt, "d-00000000", "running")
	fixedIDs(t, "d-00000000", "d-00000001")
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{})
	if err != nil || d.Name != "d-00000001" {
		t.Fatalf("desktop = %+v, err = %v; want d-00000001", d, err)
	}
}

func TestCreateDesktopGivesUpWhenNoIDIsFree(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	desktopIn(rt, "d-00000000", "running")
	fixedIDs(t, "d-00000000")
	_, err := testManager(rt).CreateDesktop(ctx, CreateOptions{})
	if err == nil || !strings.Contains(err.Error(), "free desktop ID") {
		t.Fatalf("err = %v", err)
	}
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "branch ") {
			t.Fatalf("branched although no ID was free: %q", rt.Calls())
		}
	}
}

func TestCreateDesktopLabelsTheTitleAndDescription(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	d, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", Title: "  Checkout test, user=2  ", Description: "Pays with the test card"})
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Checkout test, user=2" || d.Description != "Pays with the test card" {
		t.Fatalf("desktop = %+v", d)
	}
	got := rt.Calls()
	want := "branch adf-template->adf-a adf.description=Pays with the test card,adf.os=debian,adf.role=desktop,adf.title=Checkout test, user=2"
	if last := got[len(got)-1]; last != want {
		t.Fatalf("last call = %q, want %q", last, want)
	}
	ds, err := testManager(rt).List(ctx)
	if err != nil || len(ds) != 1 || ds[0].Title != d.Title || ds[0].Description != d.Description {
		t.Fatalf("list = %+v, %v", ds, err)
	}
}

func TestCreateDesktopWithoutATitleAddsNoLabels(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	if _, err := testManager(rt).CreateDesktop(ctx, CreateOptions{Name: "a", Title: "   "}); err != nil {
		t.Fatal(err)
	}
	labels := rt.Machines["adf-a"].Labels
	if _, ok := labels[LabelTitle]; ok {
		t.Fatalf("labels = %v, want no title", labels)
	}
	if _, ok := labels[LabelDescription]; ok {
		t.Fatalf("labels = %v, want no description", labels)
	}
}

func TestCreateDesktopChecksTextBeforeAnyWork(t *testing.T) {
	for _, o := range []CreateOptions{
		{Name: "a", Title: "two\nlines", OS: "ubuntu"},
		{Name: "a", Description: strings.Repeat("x", MaxDescription+1), OS: "ubuntu"},
		{Name: "Bad", Title: "fine", OS: "ubuntu"},
	} {
		rt := fleettest.New() // no template: any work would show in the calls
		_, err := testManager(rt).CreateDesktop(ctx, o)
		if !errors.Is(err, ErrInvalidText) && !errors.Is(err, ErrInvalidName) {
			t.Errorf("CreateDesktop(%+v) err = %v", o, err)
		}
		if calls := rt.Calls(); len(calls) != 0 {
			t.Errorf("CreateDesktop(%+v) ran %q, want nothing", o, calls)
		}
	}
}

func TestCreateOptionsValidate(t *testing.T) {
	o, err := CreateOptions{Title: " t ", Description: " d ", OS: "ubuntu"}.Validate()
	if err != nil || o != (CreateOptions{Title: "t", Description: "d", OS: "ubuntu"}) {
		t.Fatalf("Validate = %+v, %v", o, err)
	}
	if _, err := (CreateOptions{Name: "template-x"}).Validate(); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
}

func TestListReadsTitleAndDescriptionLabels(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "paused", Labels: map[string]string{
		LabelRole: RoleDesktop, LabelTitle: "Shop", LabelDescription: "Buys a backpack"}}
	ds, err := testManager(rt).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []Desktop{{Name: "a", Machine: "adf-a", State: "paused", OS: "debian", Title: "Shop", Description: "Buys a backpack"}}
	if !reflect.DeepEqual(ds, want) {
		t.Fatalf("list = %+v, want %+v", ds, want)
	}
}

func ptr(s string) *string { return &s }

// titledDesktop adds a desktop in state with a title and description.
func titledDesktop(rt *fleettest.Fake, name, state, title, description string) {
	desktopIn(rt, name, state)
	labels := rt.Machines[DesktopPrefix+name].Labels
	if title != "" {
		labels[LabelTitle] = title
	}
	if description != "" {
		labels[LabelDescription] = description
	}
}

func TestEditSetsAndClearsWithoutWaking(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "paused", "Old title", "Old description")
	d, err := testManager(rt).Edit(ctx, "a", EditOptions{Title: ptr("  New title, v=2 \U0001F600 "), Description: ptr("")})
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "a" || d.State != "paused" || d.Title != "New title, v=2 \U0001F600" || d.Description != "" {
		t.Fatalf("desktop = %+v", d)
	}
	want := []string{"label adf-a adf.title=New title, v=2 \U0001F600", "unlabel adf-a adf.description"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	labels := rt.Machines["adf-a"].Labels
	if labels[LabelTitle] != "New title, v=2 \U0001F600" || labels[LabelRole] != RoleDesktop {
		t.Fatalf("labels = %v", labels)
	}
	if _, ok := labels[LabelDescription]; ok {
		t.Fatalf("labels = %v, want the description removed", labels)
	}
	if rt.Machines["adf-a"].State != "paused" {
		t.Fatal("editing must not wake the desktop")
	}
}

func TestEditLeavesAbsentFieldsAlone(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "stopped", "Keep me", "")
	d, err := testManager(rt).Edit(ctx, "a", EditOptions{Description: ptr("Added")})
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Keep me" || d.Description != "Added" {
		t.Fatalf("desktop = %+v", d)
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, []string{"label adf-a adf.description=Added"}) {
		t.Fatalf("calls = %q", got)
	}
}

func TestEditThatChangesNothingRunsNothing(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "Same", "")
	if _, err := testManager(rt).Edit(ctx, "a", EditOptions{Title: ptr("Same"), Description: ptr("")}); err != nil {
		t.Fatal(err)
	}
	if got := rt.Calls(); len(got) != 0 {
		t.Fatalf("calls = %q, want none", got)
	}
}

func TestEditRefusesTemplatesAndMissingDesktops(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	ubuntuTemplate(rt, "running")
	m := testManager(rt)
	for _, name := range []string{"nope", "template-ubuntu"} {
		if _, err := m.Edit(ctx, name, EditOptions{Title: ptr("x")}); !errors.Is(err, ErrNotFound) {
			t.Errorf("Edit(%q) err = %v, want ErrNotFound", name, err)
		}
	}
	if _, err := m.Edit(ctx, "Bad_Name", EditOptions{Title: ptr("x")}); !errors.Is(err, ErrInvalidName) {
		t.Errorf("err = %v, want ErrInvalidName", err)
	}
	for _, mc := range rt.Machines {
		if mc.Labels[LabelTitle] != "" {
			t.Fatalf("machine %s got a title: %v", mc.Name, mc.Labels)
		}
	}
}

func TestEditChecksTheTextBeforeLookingUpTheDesktop(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "", "")
	m := testManager(rt)
	for _, e := range []EditOptions{
		{Title: ptr("a\tb")},
		{Description: ptr(strings.Repeat("x", MaxDescription+1))},
	} {
		if _, err := m.Edit(ctx, "a", e); !errors.Is(err, ErrInvalidText) {
			t.Errorf("err = %v, want ErrInvalidText", err)
		}
	}
	if _, err := m.Edit(ctx, "a", EditOptions{}); !errors.Is(err, ErrNoChange) {
		t.Errorf("err = %v, want ErrNoChange", err)
	}
	if got := rt.Calls(); len(got) != 0 {
		t.Fatalf("calls = %q, want none", got)
	}
}

func TestEditReportsALabelFailure(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "", "")
	rt.SetLabelsFunc = func(string, map[string]string) error { return errors.New("label store unavailable") }
	_, err := testManager(rt).Edit(ctx, "a", EditOptions{Title: ptr("x")})
	if err == nil || !strings.Contains(err.Error(), "label store unavailable") {
		t.Fatalf("err = %v", err)
	}
}
