package fleet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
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

func TestCleanTitleKeepsJoinersAndRightToLeftText(t *testing.T) {
	for _, in := range []string{
		"\U0001F468\u200D\U0001F469\u200D\U0001F467\u200D\U0001F466 family", // ZWJ joins the family emoji
		"\U0001F3F3\uFE0F\u200D\U0001F308",                                  // rainbow flag: variation selector and ZWJ
		"\U0001F44D\U0001F3FD 1\uFE0F\u20E3",                                // skin tone and keycap
		"\u0645\u06CC\u200C\u062E\u0648\u0627\u0647\u0645",                  // Persian needs the zero-width non-joiner
		"\u0915\u094D\u200D\u0937",                                          // Devanagari with ZWJ
		"\u05E9\u05DC\u05D5\u05DD test",                                     // right-to-left letters are text
	} {
		if got, err := CleanTitle(in); err != nil || got != in {
			t.Errorf("CleanTitle(%+q) = %+q, %v; want it kept", in, got, err)
		}
	}
}

func TestCleanTitleRefusesInvisibleFormatCharacters(t *testing.T) {
	for _, in := range []string{
		"invoice\u202Efdp.exe", // right-to-left override: shows as "invoiceexe.pdf"
		"a\u202Db", "a\u202Ab", "a\u202Bb", "a\u202Cb",
		"a\u2066b\u2069", "a\u2067b", "a\u2068b", // isolates
		"a\u200Eb", "a\u200Fb", "a\u061Cb", // direction marks
		"zero\u200Bwidth", "bom\uFEFFinside", "word\u2060joiner", "soft\u00ADhyphen",
		"tag\U000E0041\U000E0042", // tag characters can hide text from people but not from agents
		"\U0001F3F4\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", // so subdivision flags go too
	} {
		_, err := CleanTitle(in)
		if !errors.Is(err, ErrInvalidText) || !strings.Contains(err.Error(), "invisible") {
			t.Errorf("CleanTitle(%+q) err = %v, want ErrInvalidText about invisible characters", in, err)
		}
		if _, err := CleanDescription(in); !errors.Is(err, ErrInvalidText) {
			t.Errorf("CleanDescription(%+q) err = %v, want ErrInvalidText", in, err)
		}
	}
}

func TestCleanDescriptionAllowsMore(t *testing.T) {
	// smolvm refuses a label value of more than 255 characters (Unicode code points, as Go counts runes).
	if MaxDescription != 255 || MaxTitle > 255 {
		t.Fatalf("MaxDescription = %d, MaxTitle = %d; both must fit a smolvm label value (255 characters)", MaxDescription, MaxTitle)
	}
	for _, long := range []string{strings.Repeat("d", MaxDescription), strings.Repeat("\u00e9", MaxDescription), strings.Repeat("\U0001F600", MaxDescription)} {
		if got, err := CleanDescription(" " + long + " "); err != nil || got != long {
			t.Fatalf("CleanDescription(%d characters) = %d characters, %v", MaxDescription, utf8.RuneCountInString(got), err)
		}
	}
	long := strings.Repeat("d", MaxDescription)
	_, err := CleanDescription(long + "d")
	if !errors.Is(err, ErrInvalidText) || !strings.Contains(err.Error(), "description") || !strings.Contains(err.Error(), "255") {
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

func TestListMakesLabelsSetOutsideAdfSafeToShow(t *testing.T) {
	// smolvm's own CLI takes any label value, so a title may break every rule adf checks.
	rt := fleettest.New()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{
		LabelRole:        RoleDesktop,
		LabelTitle:       " invoice\u202efdp.exe\nnext\U000E0041 \U0001F468\u200d\U0001F469 ",
		LabelDescription: strings.Repeat("\u00e9", MaxDescription+40),
	}}
	ds, err := testManager(rt).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := ds[0].Title, "invoice fdp.exe next  \U0001F468\u200d\U0001F469"; got != want {
		t.Errorf("title = %+q, want %+q", got, want)
	}
	if got := ds[0].Description; got != strings.Repeat("\u00e9", MaxDescription) {
		t.Errorf("description has %d characters, want it cut to %d", utf8.RuneCountInString(got), MaxDescription)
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
	// One smolvm call, so an edit cannot half apply.
	want := []string{"relabel adf-a adf.title=New title, v=2 \U0001F600 -adf.description"}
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
	if got := rt.Calls(); !reflect.DeepEqual(got, []string{"relabel adf-a adf.description=Added"}) {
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
	rt.UpdateLabelsFunc = func(string, map[string]string, []string) error { return errors.New("label store unavailable") }
	_, err := testManager(rt).Edit(ctx, "a", EditOptions{Title: ptr("x")})
	if err == nil || !strings.Contains(err.Error(), "label store unavailable") {
		t.Fatalf("err = %v", err)
	}
	if rt.Machines["adf-a"].Labels[LabelTitle] != "" {
		t.Fatalf("labels = %v, want nothing changed", rt.Machines["adf-a"].Labels)
	}
}

const (
	writeMetaCall = "exec adf-a sh -c cat > /etc/adf-meta.json.new && mv -f /etc/adf-meta.json.new /etc/adf-meta.json"
	readOSCall    = "sh -c [ -f /etc/adf-os ] && head -c 64 /etc/adf-os || true"
	readMetaCall  = "sh -c [ -f /etc/adf-meta.json ] && head -c 16384 /etc/adf-meta.json || true"
)

// metaWrites records what Save writes into the guest's /etc/adf-meta.json; fail makes the write fail.
func metaWrites(rt *fleettest.Fake, fail error) *[]string {
	var mu sync.Mutex
	var got []string
	rt.ExecFunc = func(_, stdin string, argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), "> /etc/adf-meta.json") {
			if fail != nil {
				return nil, fail
			}
			mu.Lock()
			got = append(got, stdin)
			mu.Unlock()
		}
		return nil, nil
	}
	return &got
}

func TestSaveWritesTheTitleIntoTheDesktopFirst(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "Shop, v=2 \u00e9\U0001F600", `Buys a "backpack"; $(rm -rf /)`)
	writes := metaWrites(rt, nil)
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	want := []string{writeMetaCall, "checkpoint adf-a to /s/a.checkpoint"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if len(*writes) != 1 {
		t.Fatalf("writes = %q", *writes)
	}
	var meta struct{ Title, Description string }
	if err := json.Unmarshal([]byte((*writes)[0]), &meta); err != nil {
		t.Fatalf("not JSON: %q: %v", (*writes)[0], err)
	}
	if meta.Title != "Shop, v=2 \u00e9\U0001F600" || meta.Description != `Buys a "backpack"; $(rm -rf /)` {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestSaveWithoutATitleWritesAnEmptyRecord(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "a", "running")
	writes := metaWrites(rt, nil)
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	// Written even when empty, so a title cleared since an earlier restore does not come back.
	if len(*writes) != 1 || (*writes)[0] != "{}" {
		t.Fatalf("writes = %q, want {}", *writes)
	}
}

func TestSaveWakesADesktopBeforeWritingItsTitle(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "paused", "Shop", "")
	metaWrites(rt, nil)
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	n := len(got)
	if got[0] != "resume adf-a" || got[n-3] != writeMetaCall || got[n-2] != "checkpoint adf-a to /s/a.checkpoint" || got[n-1] != "pause adf-a" {
		t.Fatalf("calls = %q", got)
	}
}

func TestSaveStillSavesWhenTheTitleCannotBeWritten(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "Shop", "")
	metaWrites(rt, errors.New("read-only file system"))
	m := testManager(rt)
	var log bytes.Buffer
	m.Log = &log
	if err := m.Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatalf("err = %v, want the save to go ahead", err)
	}
	if got := rt.Calls(); got[len(got)-1] != "checkpoint adf-a to /s/a.checkpoint" {
		t.Fatalf("calls = %q, want a checkpoint", got)
	}
	if !strings.Contains(log.String(), "read-only file system") || !strings.Contains(log.String(), "title") {
		t.Fatalf("log = %q, want a warning with the cause", log.String())
	}
}

func TestSaveWritesTheTitleAsItIsAfterWaking(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "stopped", "Old", "Old description")
	writes := metaWrites(rt, nil)
	rt.StartFunc = func(name string, _ bool) error {
		// An edit lands while the desktop boots for the save.
		rt.Machines[name].Labels[LabelTitle] = "New"
		delete(rt.Machines[name].Labels, LabelDescription)
		return nil
	}
	if err := testManager(rt).Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatal(err)
	}
	if len(*writes) != 1 || (*writes)[0] != `{"title":"New"}` {
		t.Fatalf("writes = %q, want the title as it is after waking", *writes)
	}
}

// failMetaWrite makes the write of /etc/adf-meta.json fail, and the removal of the old file
// fail with rmErr when it is not nil.
func failMetaWrite(rt *fleettest.Fake, rmErr error) {
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		joined := strings.Join(argv, " ")
		switch {
		case strings.Contains(joined, "> /etc/adf-meta.json"):
			return nil, errors.New("disk full")
		case joined == "rm -f /etc/adf-meta.json":
			return nil, rmErr
		}
		return nil, nil
	}
}

func TestSaveRemovesTheOldTitleWhenTheNewOneCannotBeWritten(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "", "")
	failMetaWrite(rt, nil)
	m := testManager(rt)
	var log bytes.Buffer
	m.Log = &log
	if err := m.Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatalf("err = %v, want the save to go ahead", err)
	}
	want := []string{writeMetaCall, "exec adf-a rm -f /etc/adf-meta.json", "checkpoint adf-a to /s/a.checkpoint"}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %q, want %q", got, want)
	}
	if strings.Contains(log.String(), "older title") || !strings.Contains(log.String(), "without them") {
		t.Fatalf("log = %q, want a warning that the copy restores without them", log.String())
	}
}

func TestSaveWarnsWhenAnOlderTitleMayComeBack(t *testing.T) {
	rt := fleettest.New()
	titledDesktop(rt, "a", "running", "", "")
	failMetaWrite(rt, errors.New("permission denied"))
	m := testManager(rt)
	var log bytes.Buffer
	m.Log = &log
	if err := m.Save(ctx, "a", "/s/a.checkpoint", ""); err != nil {
		t.Fatalf("err = %v, want the save to go ahead", err)
	}
	if got := rt.Calls(); got[len(got)-1] != "checkpoint adf-a to /s/a.checkpoint" {
		t.Fatalf("calls = %q, want a checkpoint", got)
	}
	for _, s := range []string{"disk full", "permission denied", "an older title may come back"} {
		if !strings.Contains(log.String(), s) {
			t.Fatalf("log = %q, want %q in it", log.String(), s)
		}
	}
}

// guestSays makes Exec print out for any command line that mentions path, and nothing otherwise.
// A nil value makes that command fail.
func guestSays(rt *fleettest.Fake, out map[string]*string) {
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		joined := strings.Join(argv, " ")
		for path, v := range out {
			if strings.Contains(joined, path) {
				if v == nil {
					return nil, errors.New("exec failed")
				}
				return []byte(*v), nil
			}
		}
		return nil, nil
	}
}

func TestRestoreBringsBackTheTitleAndDescription(t *testing.T) {
	rt := fleettest.New()
	guestSays(rt, map[string]*string{"/etc/adf-meta.json": ptr(`{"title":"Shop, v=2 \u00e9","description":"Buys a backpack"}` + "\n")})
	d, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "b")
	if err != nil {
		t.Fatal(err)
	}
	if d.Title != "Shop, v=2 \u00e9" || d.Description != "Buys a backpack" {
		t.Fatalf("desktop = %+v", d)
	}
	want := []string{
		"restore adf-b from /s/a.checkpoint adf.role=desktop",
		"start adf-b branchable=false",
		"exec adf-b " + readOSCall,
		"exec adf-b " + readMetaCall,
		"label adf-b adf.description=Buys a backpack,adf.title=Shop, v=2 \u00e9",
		"exec adf-b env DISPLAY=" + image.Display + " xdotool search --onlyvisible --class firefox",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	ds, _ := testManager(rt).List(ctx)
	if len(ds) != 1 || ds[0].Title != d.Title || ds[0].Description != d.Description {
		t.Fatalf("list = %+v", ds)
	}
}

func TestRestoreSetsTheOSAndTitleInOneCall(t *testing.T) {
	rt := fleettest.New()
	guestSays(rt, map[string]*string{"/etc/adf-os": ptr("ubuntu\n"), "/etc/adf-meta.json": ptr(`{"title":"Chrome run"}`)})
	if _, err := testManager(rt).Restore(ctx, "/s/u.checkpoint", "u"); err != nil {
		t.Fatal(err)
	}
	labels := 0
	for _, c := range rt.Calls() {
		if strings.HasPrefix(c, "label ") {
			labels++
			if c != "label adf-u adf.os=ubuntu,adf.title=Chrome run" {
				t.Fatalf("label call = %q", c)
			}
		}
	}
	if labels != 1 {
		t.Fatalf("calls = %q, want one label call", rt.Calls())
	}
}

func TestRestoreSalvagesWhatTheGuestWrote(t *testing.T) {
	long := strings.Repeat("t", MaxTitle+20)
	longDesc := strings.Repeat("\u00e9", MaxDescription+50)
	for _, tc := range []struct {
		file, title, description string
	}{
		{"", "", ""},         // a save made before titles: no file
		{"not json", "", ""}, // garbage
		{"{}", "", ""},       // saved without a title
		{`{"title": 5, "description": "kept"}`, "", "kept"},
		{`{"title": "two\nlines", "description": "tab\there"}`, "", ""},
		{`{"title": "invoice\u202efdp.exe", "description": "zero\u200bwidth"}`, "", ""},
		{`{"title": "` + long + `", "description": "` + longDesc + `"}`, long[:MaxTitle], longDesc[:2*MaxDescription]},
		{`{"title": "  padded  ", "extra": {"x": 1}}`, "padded", ""},
		{`{"title": "` + strings.Repeat("x", 20000) + `"}`, "", ""}, // larger than the read limit: cut, so not JSON
	} {
		rt := fleettest.New()
		file := tc.file
		if len(file) > 16384 {
			file = file[:16384] // what head -c leaves
		}
		guestSays(rt, map[string]*string{"/etc/adf-meta.json": &file})
		d, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "b")
		if err != nil {
			t.Fatalf("file %.40q: err = %v, want the restore to go ahead", tc.file, err)
		}
		if d.Title != tc.title || d.Description != tc.description {
			t.Errorf("file %.40q: desktop = %+v, want title %q and description %q", tc.file, d, tc.title, tc.description)
		}
		labels := rt.Machines["adf-b"].Labels
		if labels[LabelTitle] != tc.title || labels[LabelDescription] != tc.description {
			t.Errorf("file %.40q: labels = %v", tc.file, labels)
		}
	}
}

func TestRestoreDropsATitleFileLargerThanItAskedFor(t *testing.T) {
	rt := fleettest.New()
	// head -c never prints more than asked, so a guest that does has changed its tools.
	huge := `{"title":"` + strings.Repeat("x", 20000) + `"}`
	guestSays(rt, map[string]*string{"/etc/adf-meta.json": &huge})
	m := testManager(rt)
	var log bytes.Buffer
	m.Log = &log
	d, err := m.Restore(ctx, "/s/a.checkpoint", "b")
	if err != nil || d.Title != "" {
		t.Fatalf("desktop = %+v, err = %v; want it restored without a title", d, err)
	}
	if !strings.Contains(log.String(), "16384") {
		t.Fatalf("log = %q, want a warning naming the limit", log.String())
	}
}

func TestRestoreRefusesAnOSFileLargerThanItAskedFor(t *testing.T) {
	rt := fleettest.New()
	guestSays(rt, map[string]*string{"/etc/adf-os": ptr("ubuntu" + strings.Repeat(" ", 100))})
	if _, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "b"); err == nil || !strings.Contains(err.Error(), "/etc/adf-os") {
		t.Fatalf("err = %v, want an error about /etc/adf-os", err)
	}
	if _, ok := rt.Machines["adf-b"]; ok {
		t.Fatal("a failed restore must leave nothing behind")
	}
}

// deadlineRuntime notes how long each Exec had before its context's deadline.
type deadlineRuntime struct {
	*fleettest.Fake
	mu   sync.Mutex
	left map[string]time.Duration // by command line; absent means no deadline
}

func (d *deadlineRuntime) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error) {
	if dl, ok := ctx.Deadline(); ok {
		d.mu.Lock()
		d.left[strings.Join(argv, " ")] = time.Until(dl)
		d.mu.Unlock()
	}
	return d.Fake.Exec(ctx, name, stdin, argv...)
}

func TestRestoreReadsTheGuestFilesWithATimeout(t *testing.T) {
	rt := &deadlineRuntime{Fake: fleettest.New(), left: map[string]time.Duration{}}
	m := NewManager(rt, nil)
	m.Poll, m.Settle, m.ReadyTimeout = time.Millisecond, 0, time.Second
	if _, err := m.Restore(ctx, "/s/a.checkpoint", "b"); err != nil {
		t.Fatal(err)
	}
	for _, call := range []string{readOSCall, readMetaCall} {
		left, ok := rt.left[call]
		if !ok || left > 10*time.Second || left < 5*time.Second {
			t.Errorf("%s: %v before the deadline (set %v), want about 10s", call, left, ok)
		}
	}
}

func TestRestoreGoesAheadWhenTheTitleCannotBeRead(t *testing.T) {
	rt := fleettest.New()
	guestSays(rt, map[string]*string{"/etc/adf-meta.json": nil})
	d, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "b")
	if err != nil || d.Title != "" {
		t.Fatalf("desktop = %+v, err = %v", d, err)
	}
	if _, ok := rt.Machines["adf-b"]; !ok {
		t.Fatal("the restored desktop must stay")
	}
}

func TestRestoreWithoutANamePicksAnID(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "d-00000000", "running")
	fixedIDs(t, "d-00000000", "d-0000000a")
	d, err := testManager(rt).Restore(ctx, "/s/a.checkpoint", "")
	if err != nil || d.Name != "d-0000000a" || d.Machine != "adf-d-0000000a" {
		t.Fatalf("desktop = %+v, err = %v", d, err)
	}
	if got := rt.Calls(); got[0] != "restore adf-d-0000000a from /s/a.checkpoint adf.role=desktop" {
		t.Fatalf("calls = %q", got)
	}
}

func TestEditOptionsSummary(t *testing.T) {
	for _, tc := range []struct {
		e    EditOptions
		want string
	}{
		{EditOptions{Title: ptr(" Shop ")}, `title "Shop"`},
		{EditOptions{Title: ptr("")}, "title cleared"},
		{EditOptions{Description: ptr("x")}, "description set"},
		{EditOptions{Title: ptr(strings.Repeat("a", 50)), Description: ptr(" ")}, `title "` + strings.Repeat("a", 40) + `...", description cleared`},
		{EditOptions{}, ""},
	} {
		if got := tc.e.Summary(); got != tc.want {
			t.Errorf("Summary(%+v) = %q, want %q", tc.e, got, tc.want)
		}
	}
}

func TestRestoreGoesAheadWhenTheTitleCannotBeLabelled(t *testing.T) {
	rt := fleettest.New()
	guestSays(rt, map[string]*string{"/etc/adf-os": ptr("ubuntu"), "/etc/adf-meta.json": ptr(`{"title":"Shop","description":"d"}`)})
	rt.SetLabelsFunc = func(_ string, labels map[string]string) error {
		if _, ok := labels[LabelTitle]; ok {
			return errors.New("label refused")
		}
		return nil
	}
	m := testManager(rt)
	var log bytes.Buffer
	m.Log = &log
	d, err := m.Restore(ctx, "/s/u.checkpoint", "u")
	if err != nil {
		t.Fatalf("err = %v, want the restore to go ahead without the title", err)
	}
	if d.Title != "" || d.Description != "" || d.OS != "ubuntu" {
		t.Fatalf("desktop = %+v", d)
	}
	if l := rt.Machines["adf-u"].Labels; l[LabelOS] != "ubuntu" || l[LabelTitle] != "" {
		t.Fatalf("labels = %v, want the OS and no title", l)
	}
	if !strings.Contains(log.String(), "label refused") {
		t.Fatalf("log = %q, want the cause", log.String())
	}
}
