package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

var testPNG = append([]byte("\x89PNG\r\n\x1a\n"), []byte("fake image")...)

// newTestRuntime returns a fake runtime with a warm, provisioned template whose
// screenshots return testPNG.
func newTestRuntime() *fleettest.Fake {
	rt := fleettest.New()
	rt.Machines[fleet.TemplateName] = &smolvm.Machine{Name: fleet.TemplateName, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate}}
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		switch {
		case argv[0] == "cat":
			return []byte(image.Debian.Version), nil
		case len(argv) > 2 && argv[2] == "sh":
			return testPNG, nil
		}
		return nil, nil
	}
	return rt
}

// connect starts the MCP server on rt and returns a connected client session.
func connect(t *testing.T, rt *fleettest.Fake) *mcp.ClientSession {
	t.Helper()
	return connectWith(t, rt, Options{Version: "test"})
}

// connectWith starts the MCP server on rt with opts and returns a connected client session.
func connectWith(t *testing.T, rt *fleettest.Fake, opts Options) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	m := fleet.NewManager(rt, nil)
	m.Settle = 0
	// Never bind a real port in tests.
	var nextPort atomic.Int64
	nextPort.Store(49151)
	m.FreePort = func() (int, error) { return int(nextPort.Add(1)), nil }
	server := New(m, opts)
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs
}

func call(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	return res
}

func text(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, tc.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func images(res *mcp.CallToolResult) [][]byte {
	var out [][]byte
	for _, c := range res.Content {
		if ic, ok := c.(*mcp.ImageContent); ok {
			out = append(out, ic.Data)
		}
	}
	return out
}

func TestInstructionsGuideAgents(t *testing.T) {
	got := connect(t, newTestRuntime()).InitializeResult().Instructions
	for _, want := range []string{"fleet_status", "subagents in parallel", "adf console", "delete the desktops you created", "did not create", "ubuntu", "title", "leave out name", "desktop ID", "edit_desktop"} {
		if !strings.Contains(got, want) {
			t.Errorf("instructions do not mention %q:\n%s", want, got)
		}
	}
}

func TestListDesktops(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	res := call(t, connect(t, rt), "list_desktops", map[string]any{})
	if res.IsError {
		t.Fatal(text(res))
	}
	var out struct {
		Desktops []struct{ Name, State string } `json:"desktops"`
	}
	if err := json.Unmarshal([]byte(text(res)), &out); err != nil {
		t.Fatalf("result is not JSON: %v: %s", err, text(res))
	}
	if len(out.Desktops) != 1 || out.Desktops[0].Name != "a" || out.Desktops[0].State != "running" {
		t.Fatalf("desktops = %+v", out.Desktops)
	}
}

func TestListDesktopsEmptyIsArray(t *testing.T) {
	res := call(t, connect(t, newTestRuntime()), "list_desktops", map[string]any{})
	if res.IsError || !strings.Contains(text(res), `"desktops":[]`) {
		t.Fatalf("result = %s", text(res))
	}
}

func TestCreateDesktopReturnsScreenshot(t *testing.T) {
	rt := newTestRuntime()
	res := call(t, connect(t, rt), "create_desktop", map[string]any{"name": "a"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if !strings.Contains(text(res), `created desktop "a"`) {
		t.Fatalf("text = %q", text(res))
	}
	if imgs := images(res); len(imgs) != 1 || !bytes.Equal(imgs[0], testPNG) {
		t.Fatalf("want one screenshot, got %d images", len(imgs))
	}
	if _, ok := rt.Machines["adf-a"]; !ok {
		t.Fatal("desktop machine was not created")
	}
}

func TestCreateDesktopBadNameIsToolError(t *testing.T) {
	res := call(t, connect(t, newTestRuntime()), "create_desktop", map[string]any{"name": "Bad Name"})
	if !res.IsError {
		t.Fatal("expected a tool error")
	}
}

func TestDeleteDesktop(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	res := call(t, connect(t, rt), "delete_desktop", map[string]any{"name": "a"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if _, ok := rt.Machines["adf-a"]; ok {
		t.Fatal("desktop still exists")
	}
}

func TestToolsAreListedWithDescriptions(t *testing.T) {
	cs := connect(t, newTestRuntime())
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tool := range res.Tools {
		if tool.Description == "" {
			t.Errorf("tool %s has no description", tool.Name)
		}
		got[tool.Name] = true
	}
	for _, name := range wantTools {
		if !got[name] {
			t.Errorf("tool %s is missing", name)
		}
	}
}

// wantTools grows as tools are added in later tasks.
var wantTools = []string{"list_desktops", "create_desktop", "delete_desktop", "screenshot", "click",
	"move_mouse", "drag", "scroll", "type_text", "press_key", "cursor_position", "run_command",
	"start_desktop", "pause_desktop", "fleet_status", "edit_desktop"}

func desktopRuntime() *fleettest.Fake {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	return rt
}

func TestActionsRunXdotoolAndReturnScreenshots(t *testing.T) {
	cases := []struct {
		tool string
		args map[string]any
		want string // expected exec call
	}{
		{"click", map[string]any{"desktop": "a", "x": 10, "y": 20}, "exec adf-a env DISPLAY=:1 xdotool mousemove 10 20 click 1"},
		{"click", map[string]any{"desktop": "a", "x": 10, "y": 20, "button": "right", "double": true},
			"exec adf-a env DISPLAY=:1 xdotool mousemove 10 20 click --repeat 2 --delay 80 3"},
		{"move_mouse", map[string]any{"desktop": "a", "x": 5, "y": 6}, "exec adf-a env DISPLAY=:1 xdotool mousemove 5 6"},
		{"drag", map[string]any{"desktop": "a", "from_x": 1, "from_y": 2, "to_x": 30, "to_y": 40},
			"exec adf-a env DISPLAY=:1 xdotool mousemove 1 2 mousedown 1 mousemove 30 40 mouseup 1"},
		{"scroll", map[string]any{"desktop": "a", "x": 100, "y": 200}, "exec adf-a env DISPLAY=:1 xdotool mousemove 100 200 click --repeat 3 5"},
		{"scroll", map[string]any{"desktop": "a", "x": 100, "y": 200, "direction": "up", "amount": 2},
			"exec adf-a env DISPLAY=:1 xdotool mousemove 100 200 click --repeat 2 4"},
		{"type_text", map[string]any{"desktop": "a", "text": "hello"}, "exec adf-a env DISPLAY=:1 xdotool type --delay 12 -- hello"},
		{"press_key", map[string]any{"desktop": "a", "keys": "ctrl+l"}, "exec adf-a env DISPLAY=:1 xdotool key -- ctrl+l"},
	}
	for _, tc := range cases {
		t.Run(tc.tool, func(t *testing.T) {
			rt := desktopRuntime()
			res := call(t, connect(t, rt), tc.tool, tc.args)
			if res.IsError {
				t.Fatal(text(res))
			}
			calls := rt.Calls()
			if calls[0] != tc.want {
				t.Fatalf("first call = %q\nwant         %q", calls[0], tc.want)
			}
			if imgs := images(res); len(imgs) != 1 {
				t.Fatalf("want a follow-up screenshot, got %d images", len(imgs))
			}
		})
	}
}

func TestActionWithoutScreenshot(t *testing.T) {
	rt := desktopRuntime()
	res := call(t, connect(t, rt), "click", map[string]any{"desktop": "a", "x": 1, "y": 1, "screenshot": false})
	if res.IsError || len(images(res)) != 0 || len(rt.Calls()) != 1 {
		t.Fatalf("isError=%v images=%d calls=%q", res.IsError, len(images(res)), rt.Calls())
	}
}

func TestScreenshotTool(t *testing.T) {
	res := call(t, connect(t, desktopRuntime()), "screenshot", map[string]any{"desktop": "a"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if imgs := images(res); len(imgs) != 1 || !bytes.Equal(imgs[0], testPNG) {
		t.Fatal("expected the screenshot bytes")
	}
}

func TestScreenshotWaitOutOfRange(t *testing.T) {
	res := call(t, connect(t, desktopRuntime()), "screenshot", map[string]any{"desktop": "a", "wait_seconds": 31})
	if !res.IsError {
		t.Fatal("expected a tool error for wait_seconds above 30")
	}
}

func TestOutOfScreenClickIsToolErrorWithoutExec(t *testing.T) {
	rt := desktopRuntime()
	res := call(t, connect(t, rt), "click", map[string]any{"desktop": "a", "x": 5000, "y": 1})
	if !res.IsError || len(rt.Calls()) != 0 {
		t.Fatalf("isError=%v calls=%q", res.IsError, rt.Calls())
	}
}

func TestCursorPosition(t *testing.T) {
	rt := desktopRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		return []byte("X=7\nY=9\nSCREEN=0\nWINDOW=1\n"), nil
	}
	res := call(t, connect(t, rt), "cursor_position", map[string]any{"desktop": "a"})
	if res.IsError || !strings.Contains(text(res), `"x":7`) || !strings.Contains(text(res), `"y":9`) {
		t.Fatalf("result = %s", text(res))
	}
}

func TestUnknownDesktopExplainsWhatToDo(t *testing.T) {
	rt := newTestRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		return nil, &smolvm.Error{Code: "NOT_FOUND", Message: "vm not found: adf-zzz"}
	}
	res := call(t, connect(t, rt), "screenshot", map[string]any{"desktop": "zzz"})
	if !res.IsError || !strings.Contains(text(res), "create_desktop") {
		t.Fatalf("result = %s", text(res))
	}
}

func TestRunCommandSuccess(t *testing.T) {
	rt := desktopRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte("hi\n"), nil }
	res := call(t, connect(t, rt), "run_command", map[string]any{"desktop": "a", "command": "echo hi"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if got := rt.Calls()[0]; got != "exec adf-a sh -c echo hi" {
		t.Fatalf("call = %q", got)
	}
	var out struct {
		ExitCode int    `json:"exit_code"`
		Stdout   string `json:"stdout"`
	}
	if err := json.Unmarshal([]byte(text(res)), &out); err != nil || out.ExitCode != 0 || out.Stdout != "hi\n" {
		t.Fatalf("out=%+v err=%v text=%s", out, err, text(res))
	}
}

func TestRunCommandNonZeroExitIsAResultNotAnError(t *testing.T) {
	rt := desktopRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		return []byte("partial"), &runner.ExitError{Name: "smolvm", Code: 3, Stderr: []byte("bad thing\n")}
	}
	res := call(t, connect(t, rt), "run_command", map[string]any{"desktop": "a", "command": "false"})
	if res.IsError {
		t.Fatalf("non-zero exit must not be a tool error: %s", text(res))
	}
	for _, want := range []string{`"exit_code":3`, `"stdout":"partial"`, `"stderr":"bad thing\n"`} {
		if !strings.Contains(text(res), want) {
			t.Errorf("result %s is missing %s", text(res), want)
		}
	}
}

func TestRunCommandTruncatesLongOutput(t *testing.T) {
	rt := desktopRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return bytes.Repeat([]byte("x"), maxOutput+100), nil }
	res := call(t, connect(t, rt), "run_command", map[string]any{"desktop": "a", "command": "yes"})
	if res.IsError || !strings.Contains(text(res), "[truncated") {
		t.Fatalf("expected truncation marker, got %d bytes", len(text(res)))
	}
}

func TestRunCommandOtherErrorsAreToolErrors(t *testing.T) {
	rt := desktopRuntime()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return nil, errors.New("smolvm crashed") }
	res := call(t, connect(t, rt), "run_command", map[string]any{"desktop": "a", "command": "true"})
	if !res.IsError {
		t.Fatal("expected a tool error")
	}
}

type memRecorder struct {
	mu     sync.Mutex
	events []activity.Event
}

func (m *memRecorder) Record(e activity.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, e)
}

func (m *memRecorder) all() []activity.Event {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]activity.Event(nil), m.events...)
}

func TestToolCallsAreRecorded(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	if res := call(t, cs, "click", map[string]any{"desktop": "a", "x": 10, "y": 20, "screenshot": false}); res.IsError {
		t.Fatal(text(res))
	}
	ev := rec.all()
	if len(ev) != 1 {
		t.Fatalf("events = %+v", ev)
	}
	e := ev[0]
	if e.Desktop != "a" || e.Source != activity.SourceAgent || e.Action != "click" || !e.OK || e.Detail != "(10, 20)" || e.Time.IsZero() {
		t.Fatalf("event = %+v", e)
	}
}

func TestFailedToolCallIsRecordedAsError(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "click", map[string]any{"desktop": "a", "x": 5000, "y": 1})
	if ev := rec.all(); len(ev) != 1 || ev[0].OK || ev[0].Error == "" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestTypedTextIsNotRecorded(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "type_text", map[string]any{"desktop": "a", "text": "hunter2", "screenshot": false})
	if ev := rec.all(); len(ev) != 1 || ev[0].Detail != "7 characters" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestListDesktopsIsNotRecorded(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "list_desktops", map[string]any{})
	if ev := rec.all(); len(ev) != 0 {
		t.Fatalf("events = %+v", ev)
	}
}

func TestPauseAndStartDesktop(t *testing.T) {
	rt := desktopRuntime()
	cs := connect(t, rt)
	if res := call(t, cs, "pause_desktop", map[string]any{"name": "a"}); res.IsError {
		t.Fatal(text(res))
	}
	if rt.Machines["adf-a"].State != "paused" {
		t.Fatal("desktop is still running")
	}
	res := call(t, cs, "start_desktop", map[string]any{"name": "a"})
	if res.IsError || len(images(res)) != 1 || !strings.Contains(text(res), `started desktop "a"`) {
		t.Fatalf("isError=%v images=%d text=%q", res.IsError, len(images(res)), text(res))
	}
	if rt.Machines["adf-a"].State != "running" {
		t.Fatal("desktop did not resume")
	}
}

func TestFleetStatus(t *testing.T) {
	res := call(t, connect(t, desktopRuntime()), "fleet_status", map[string]any{})
	if res.IsError || !strings.Contains(text(res), `"running":1`) || !strings.Contains(text(res), `"more_that_fit"`) ||
		!strings.Contains(text(res), `"templates":[{"os":"debian","state":"running"},{"os":"ubuntu","state":"missing"}]`) {
		t.Fatalf("result = %s", text(res))
	}
}

func TestCreateDesktopReportsProgress(t *testing.T) {
	heartbeat = 5 * time.Millisecond
	t.Cleanup(func() { heartbeat = 10 * time.Second })
	rt := fleettest.New() // no template yet: the first create builds it
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		switch {
		case argv[0] == "cat":
			return nil, errors.New("not provisioned")
		case strings.Contains(strings.Join(argv, " "), "adf-setup.sh"):
			time.Sleep(30 * time.Millisecond) // a slow package install
		case len(argv) > 2 && argv[2] == "sh":
			return testPNG, nil
		}
		return nil, nil
	}
	ctx := context.Background()
	m := fleet.NewManager(rt, nil)
	m.Poll, m.Settle = time.Millisecond, 0
	server := New(m, Options{Version: "test"})
	st, ct := mcp.NewInMemoryTransports()
	ss, err := server.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	var mu sync.Mutex
	var msgs []string
	client := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "0"}, &mcp.ClientOptions{
		ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
			mu.Lock()
			msgs = append(msgs, req.Params.Message)
			mu.Unlock()
		},
	})
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	params := &mcp.CallToolParams{Name: "create_desktop", Arguments: map[string]any{"name": "a"}}
	params.SetProgressToken("p1")
	res, err := cs.CallTool(ctx, params)
	if err != nil || res.IsError {
		t.Fatalf("err=%v result=%s", err, text(res))
	}
	deadline := time.Now().Add(time.Second)
	for {
		mu.Lock()
		joined, n := strings.Join(msgs, " | "), len(msgs)
		mu.Unlock()
		if strings.Contains(joined, "installing desktop packages") && n >= 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("progress messages = %q", joined)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// addUbuntuTemplate adds a warm, provisioned Ubuntu template to rt.
func addUbuntuTemplate(rt *fleettest.Fake) {
	name := fleet.TemplateFor("ubuntu")
	rt.Machines[name] = &smolvm.Machine{Name: name, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelOS: "ubuntu"}}
	next := rt.ExecFunc
	rt.ExecFunc = func(machine, stdin string, argv []string) ([]byte, error) {
		if machine == name && argv[0] == "cat" {
			return []byte(image.Ubuntu.Version), nil
		}
		return next(machine, stdin, argv)
	}
}

func TestCreateUbuntuDesktop(t *testing.T) {
	rt := newTestRuntime()
	addUbuntuTemplate(rt)
	rec := &memRecorder{}
	cs := connectWith(t, rt, Options{Version: "test", Activity: rec})
	res := call(t, cs, "create_desktop", map[string]any{"name": "u", "os": "ubuntu"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if !strings.Contains(text(res), `created desktop "u" (ubuntu)`) {
		t.Fatalf("text = %q", text(res))
	}
	if m := rt.Machines["adf-u"]; m == nil || m.Labels[fleet.LabelOS] != "ubuntu" || m.ParentMachine != fleet.TemplateFor("ubuntu") {
		t.Fatalf("machine = %+v", m)
	}
	res = call(t, cs, "list_desktops", map[string]any{})
	if !strings.Contains(text(res), `{"name":"u","os":"ubuntu","state":"running"}`) {
		t.Fatalf("list = %s", text(res))
	}
	ev := rec.all()
	if len(ev) == 0 || ev[0].Action != "create_desktop" || ev[0].Detail != "ubuntu" {
		t.Fatalf("events = %+v", ev)
	}
}

func TestCreateDesktopRejectsUnknownOS(t *testing.T) {
	rt := newTestRuntime()
	res := call(t, connect(t, rt), "create_desktop", map[string]any{"name": "w", "os": "windows"})
	if !res.IsError {
		t.Fatalf("want a tool error, got %s", text(res))
	}
	for _, want := range []string{"debian", "ubuntu"} {
		if !strings.Contains(text(res), want) {
			t.Errorf("error does not list %q: %s", want, text(res))
		}
	}
	if _, ok := rt.Machines["adf-w"]; ok {
		t.Fatal("no desktop may be created for an unknown OS")
	}
}

func TestCreateDesktopChecksNameBeforeBuildingTemplate(t *testing.T) {
	rt := newTestRuntime() // no Ubuntu template
	res := call(t, connect(t, rt), "create_desktop", map[string]any{"name": "Bad Name", "os": "ubuntu"})
	if !res.IsError {
		t.Fatalf("want a tool error, got %s", text(res))
	}
	if _, ok := rt.Machines[fleet.TemplateFor("ubuntu")]; ok {
		t.Fatal("a bad name must fail before any template is built")
	}
}

func TestCreateDesktopSchemaListsTheCatalog(t *testing.T) {
	res, err := connect(t, newTestRuntime()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "create_desktop" {
			continue
		}
		b, _ := json.Marshal(tool.InputSchema)
		if !strings.Contains(string(b), `"default":"debian"`) {
			t.Errorf("schema has no default: %s", b)
		}
		if !strings.Contains(string(b), `"enum":["debian","ubuntu"]`) {
			t.Errorf("schema = %s", b)
		}
		if !strings.Contains(tool.Description, "ubuntu (Ubuntu 26.04 with Xfce and Google Chrome)") {
			t.Errorf("description = %q", tool.Description)
		}
		return
	}
	t.Fatal("create_desktop is missing")
}

func TestCreateDesktopDoesNotWaitForAnotherOSTemplateBuild(t *testing.T) {
	rt := newTestRuntime() // warm Debian template, no Ubuntu template
	release := make(chan struct{})
	started := make(chan struct{})
	var once sync.Once
	ubuntu := fleet.TemplateFor("ubuntu")
	next := rt.ExecFunc
	rt.ExecFunc = func(machine, stdin string, argv []string) ([]byte, error) {
		if machine == ubuntu {
			if argv[0] == "cat" {
				return nil, errors.New("not provisioned")
			}
			once.Do(func() { close(started) })
			<-release // the Ubuntu build is slow
		}
		return next(machine, stdin, argv)
	}
	cs := connect(t, rt)
	type outcome struct {
		res *mcp.CallToolResult
		err error
	}
	create := func(args map[string]any) chan outcome {
		c := make(chan outcome, 1)
		go func() {
			res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "create_desktop", Arguments: args})
			c <- outcome{res, err}
		}()
		return c
	}
	done := create(map[string]any{"name": "u", "os": "ubuntu"})
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the Ubuntu build never started")
	}
	deb := create(map[string]any{"name": "d"})
	select {
	case o := <-deb:
		if o.err != nil || o.res.IsError {
			t.Errorf("debian create: %v %v", o.err, o.res)
		}
	case <-time.After(2 * time.Second):
		close(release)
		t.Fatal("a Debian create waited for the Ubuntu template build")
	}
	close(release)
	select {
	case o := <-done:
		if o.err != nil || o.res.IsError {
			t.Errorf("ubuntu create: %v %v", o.err, o.res)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the Ubuntu create never finished")
	}
}

func TestCreateDesktopWithBrowserControl(t *testing.T) {
	rt := newTestRuntime()
	cs := connect(t, rt)
	res := call(t, cs, "create_desktop", map[string]any{"name": "a", "browser_control": true})
	if res.IsError {
		t.Fatal(text(res))
	}
	if !strings.Contains(text(res), "browser control: ws://127.0.0.1:") {
		t.Fatalf("text = %q", text(res))
	}
	if !strings.Contains(strings.Join(rt.Calls(), "\n"), "publish adf-a ") {
		t.Fatal("no port was published")
	}
	list := call(t, cs, "list_desktops", map[string]any{})
	var out struct {
		Desktops []struct {
			Name    string `json:"name"`
			OS      string `json:"os"`
			BidiURL string `json:"bidi_url"`
		} `json:"desktops"`
	}
	b, _ := json.Marshal(list.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Desktops) == 1 && out.Desktops[0].OS != "debian" {
		t.Fatalf("os = %q, want debian", out.Desktops[0].OS)
	}
	if len(out.Desktops) != 1 || !strings.HasPrefix(out.Desktops[0].BidiURL, "ws://127.0.0.1:") || !strings.HasSuffix(out.Desktops[0].BidiURL, "/session") {
		t.Fatalf("list = %+v", out)
	}
	if !strings.Contains(text(res), "browser control: "+out.Desktops[0].BidiURL+" ") {
		t.Fatalf("create text %q does not carry the list's URL %q", text(res), out.Desktops[0].BidiURL)
	}
}

func TestCreateDesktopWithoutBrowserControlLeavesFirefoxAlone(t *testing.T) {
	rt := newTestRuntime()
	cs := connect(t, rt)
	res := call(t, cs, "create_desktop", map[string]any{"name": "a"})
	if res.IsError {
		t.Fatal(text(res))
	}
	if strings.Contains(text(res), "browser control") {
		t.Fatalf("text = %q", text(res))
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "publish") || strings.Contains(c, "remote-debugging-port") {
			t.Fatalf("unexpected call %q", c)
		}
	}
	list := call(t, cs, "list_desktops", map[string]any{})
	b, _ := json.Marshal(list.StructuredContent)
	if strings.Contains(string(b), "bidi_url") {
		t.Fatalf("list = %s", b)
	}
}

func TestCreateDesktopBrowserControlFailureSaysSo(t *testing.T) {
	rt := newTestRuntime()
	rt.PublishFunc = func(string, int, int) error { return errors.New("no port") }
	rec := &memRecorder{}
	cs := connectWith(t, rt, Options{Version: "test", Activity: rec})
	res := call(t, cs, "create_desktop", map[string]any{"name": "a", "browser_control": true})
	// Callers match /browser control failed/ and splits at "): ".
	if !res.IsError || !strings.Contains(text(res), "browser control failed") || !strings.Contains(text(res), "(delete it or use it without)") ||
		!strings.Contains(text(res), `): browser control in "a": `) {
		t.Fatalf("res = %v %q", res.IsError, text(res))
	}
	if !strings.Contains(strings.Join(rt.Calls(), "\n"), "sh -c "+image.Debian.NormalBrowser) {
		t.Fatal("the normal browser was not restored")
	}
	list := call(t, cs, "list_desktops", map[string]any{})
	if b, _ := json.Marshal(list.StructuredContent); !strings.Contains(string(b), `"name":"a"`) || strings.Contains(string(b), "bidi_url") {
		t.Fatalf("list = %s", b)
	}
	ev := rec.all()
	if len(ev) != 1 || ev[0].OK || ev[0].Detail != "debian, browser control" || !strings.Contains(ev[0].Error, "browser control failed") {
		t.Fatalf("events = %+v", ev)
	}
}

func TestCreateDesktopBrowserNotRestoredSaysDelete(t *testing.T) {
	rt := newTestRuntime()
	rt.PublishFunc = func(string, int, int) error { return errors.New("no port") }
	base := rt.ExecFunc
	rt.ExecFunc = func(m, u string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[2] == image.Debian.NormalBrowser {
			return nil, errors.New("exec failed")
		}
		return base(m, u, argv)
	}
	res := call(t, connect(t, rt), "create_desktop", map[string]any{"name": "a", "browser_control": true})
	got := text(res)
	if !res.IsError || !strings.Contains(got, "browser control failed") || !strings.Contains(got, "(delete it: its normal browser could not be restarted)") ||
		strings.Contains(got, "use it without") || !strings.Contains(got, `): browser control in "a": `) {
		t.Fatalf("res = %v %q", res.IsError, got)
	}
}

func TestListDesktopsHidesBidiURLUnlessRunning(t *testing.T) {
	rt := newTestRuntime()
	rt.Machines["adf-a"] = &smolvm.Machine{Name: "adf-a", State: "stopped", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop},
		PortMappings: []smolvm.PortMapping{{Host: 49200, Guest: image.BrowserPort}}}
	b, _ := json.Marshal(call(t, connect(t, rt), "list_desktops", map[string]any{}).StructuredContent)
	if strings.Contains(string(b), "bidi_url") {
		t.Fatalf("list = %s", b)
	}
}

func TestCreateDesktopActivityDetail(t *testing.T) {
	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"name": "a", "browser_control": true}, "debian, browser control"},
		{map[string]any{"name": "b", "os": "debian", "browser_control": true}, "debian, browser control"},
		{map[string]any{"name": "c"}, "debian"},
	} {
		rec := &memRecorder{}
		cs := connectWith(t, newTestRuntime(), Options{Version: "test", Activity: rec})
		if res := call(t, cs, "create_desktop", tc.args); res.IsError {
			t.Fatal(text(res))
		}
		if ev := rec.all(); len(ev) != 1 || ev[0].Detail != tc.want {
			t.Fatalf("events = %+v, want detail %q", ev, tc.want)
		}
	}
}

func TestCreateDetailNamesTheOSAndBrowserControl(t *testing.T) {
	for in, want := range map[createIn]string{
		{Name: "a"}:                                     "debian",
		{Name: "a", OS: "ubuntu"}:                       "ubuntu",
		{Name: "a", BrowserControl: true}:               "debian, browser control",
		{Name: "a", OS: "ubuntu", BrowserControl: true}: "ubuntu, browser control",
	} {
		if got := createDetail(in); got != want {
			t.Errorf("createDetail(%+v) = %q, want %q", in, got, want)
		}
	}
}

func TestQuietScreenshotLeavesOnlyAQuietMark(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	res := call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true})
	if res.IsError {
		t.Fatal(text(res))
	}
	if imgs := images(res); len(imgs) != 1 || !bytes.Equal(imgs[0], testPNG) {
		t.Fatal("a quiet screenshot must still return the image")
	}
	ev := rec.all()
	if len(ev) != 1 || !ev[0].Quiet || ev[0].Desktop != "a" || ev[0].Action != "screenshot" || ev[0].Time.IsZero() {
		t.Fatalf("events = %+v", ev)
	}
}

func TestQuietScreenshotErrorTextIsNotRecorded(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	if res := call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true, "wait_seconds": 31}); !res.IsError {
		t.Fatal("expected a tool error")
	}
	for _, e := range rec.all() {
		if !e.Quiet || e.Error != "" || e.Detail != "" {
			t.Fatalf("event = %+v", e)
		}
	}
}

func TestQuietMarksAreThrottledPerDesktop(t *testing.T) {
	rec := &memRecorder{}
	rt := desktopRuntime()
	rt.Machines["adf-b"] = &smolvm.Machine{Name: "adf-b", State: "running", Labels: map[string]string{fleet.LabelRole: fleet.RoleDesktop}}
	cs := connectWith(t, rt, Options{Version: "test", Activity: rec})
	for i := 0; i < 5; i++ {
		call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true})
	}
	call(t, cs, "screenshot", map[string]any{"desktop": "b", "quiet": true})
	ev := rec.all()
	if len(ev) != 2 || ev[0].Desktop != "a" || ev[1].Desktop != "b" {
		t.Fatalf("events = %+v", ev)
	}
	// A normal screenshot is never throttled.
	call(t, cs, "screenshot", map[string]any{"desktop": "a"})
	call(t, cs, "screenshot", map[string]any{"desktop": "a"})
	if ev := rec.all(); len(ev) != 4 || ev[3].Quiet {
		t.Fatalf("events = %+v", ev)
	}
}

func TestQuietMarkIsWrittenAgainAfterTheInterval(t *testing.T) {
	old := quietInterval
	quietInterval = 0
	defer func() { quietInterval = old }()
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true})
	call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true})
	if ev := rec.all(); len(ev) != 2 {
		t.Fatalf("events = %+v", ev)
	}
}

func TestQuietScreenshotCountsAsActivity(t *testing.T) {
	log := &activity.Log{Path: filepath.Join(t.TempDir(), "activity.jsonl")}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: log})
	call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": true})
	last, err := activity.LastActive(log.Path)
	if err != nil || last["a"].IsZero() {
		t.Fatalf("last = %v err = %v", last, err)
	}
}

func TestNormalScreenshotIsRecorded(t *testing.T) {
	rec := &memRecorder{}
	cs := connectWith(t, desktopRuntime(), Options{Version: "test", Activity: rec})
	call(t, cs, "screenshot", map[string]any{"desktop": "a"})
	call(t, cs, "screenshot", map[string]any{"desktop": "a", "quiet": false})
	if ev := rec.all(); len(ev) != 2 || ev[0].Action != "screenshot" || ev[0].Quiet || ev[1].Quiet {
		t.Fatalf("events = %+v", ev)
	}
}

func TestScreenshotQuietIsOptionalInTheSchema(t *testing.T) {
	cs := connect(t, newTestRuntime())
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "screenshot" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Properties["quiet"]; !ok {
			t.Fatalf("no quiet property: %s", raw)
		}
		if len(s.Required) != 1 || s.Required[0] != "desktop" {
			t.Fatalf("required = %v", s.Required)
		}
		return
	}
	t.Fatal("screenshot tool not listed")
}

func TestCreateDesktopBrowserControlIsOptionalInTheSchema(t *testing.T) {
	cs := connect(t, newTestRuntime())
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "create_desktop" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Required   []string       `json:"required"`
			Properties map[string]any `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if _, ok := s.Properties["browser_control"]; !ok {
			t.Fatalf("no browser_control property: %s", raw)
		}
		if len(s.Required) != 0 { // even name is optional: adf picks an ID
			t.Fatalf("required = %v", s.Required)
		}
		return
	}
	t.Fatal("create_desktop tool not listed")
}

func TestCreateDesktopRefusesBrowserControlOnUbuntuBeforeTemplateWork(t *testing.T) {
	rt := newTestRuntime() // no Ubuntu template: any template work would show in the calls
	rec := &memRecorder{}
	cs := connectWith(t, rt, Options{Version: "test", Activity: rec})
	res := call(t, cs, "create_desktop", map[string]any{"name": "u", "os": "ubuntu", "browser_control": true})
	want := `browser_control works only with os "debian" (Firefox); ubuntu desktops do not offer it yet`
	if !res.IsError || text(res) != want {
		t.Fatalf("res = %v %q, want the error %q", res.IsError, text(res), want)
	}
	if calls := rt.Calls(); len(calls) != 0 {
		t.Fatalf("calls = %q, want none", calls)
	}
	if _, ok := rt.Machines["adf-u"]; ok {
		t.Fatal("a refused create must not make the desktop")
	}
	if ev := rec.all(); len(ev) != 1 || ev[0].OK || ev[0].Detail != "ubuntu, browser control" || ev[0].Error != want {
		t.Fatalf("events = %+v", ev)
	}
}

func TestCreateDesktopBrowserControlSaysDebianOnly(t *testing.T) {
	res, err := connect(t, newTestRuntime()).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range res.Tools {
		if tool.Name != "create_desktop" {
			continue
		}
		raw, _ := json.Marshal(tool.InputSchema)
		var s struct {
			Properties map[string]struct {
				Description string `json:"description"`
			} `json:"properties"`
		}
		if err := json.Unmarshal(raw, &s); err != nil {
			t.Fatal(err)
		}
		if d := s.Properties["browser_control"].Description; !strings.HasPrefix(d, `Debian only (os "debian", with Firefox)`) {
			t.Fatalf("browser_control description = %q", d)
		}
		return
	}
	t.Fatal("create_desktop tool not listed")
}
