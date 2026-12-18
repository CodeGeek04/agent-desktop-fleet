# Browser Control Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let a caller ask for a desktop whose Firefox can be driven and watched over WebDriver BiDi from this computer, so a QA tool can record network requests, console messages and the element under the pointer.

**Architecture:** Opt-in per desktop. `create_desktop` gets `browser_control: true`; adf then restarts Firefox inside that one desktop with `--remote-debugging-port 9222` and publishes the guest port on a free loopback port of this computer with `smolvm machine update -p`. `list_desktops` reports `bidi_url` for such desktops. The image, the template and every other desktop stay exactly as they are, because a browser with remote control on tells sites it is automated (`navigator.webdriver` is true).

**Tech Stack:** Go, smolvm 1.41.4, Firefox ESR 153 (WebDriver BiDi), the MCP Go SDK.

**Checked by hand on 18 Dec 2026** (a scratch desktop, since deleted):
- `smolvm machine update --name adf-X -p HOST:9222` works on a running branch and applies at once.
- smolvm forwards to the guest's loopback, so Firefox (which listens on 127.0.0.1 only) needs no relay.
- Firefox's server answers `400 Bad request` unless the Host header is exactly `127.0.0.1:9222` or `localhost:9222`, whatever port the client dialled. `--remote-allow-hosts` does not change this. Clients must send that header (Node's `ws` package can; the built-in WebSocket cannot).
- Firefox allows one BiDi session at a time, and a session whose client vanished without `session.end` blocks new ones until Firefox restarts.

---

## File structure

```
internal/smolvm/client.go        Machine.PortMappings, PortMapping, Client.PublishPort
internal/smolvm/client_test.go   parsing and arguments
internal/fleet/fleet.go          Runtime.PublishPort, Desktop.BrowserPort, Manager.FreePort, EnableBrowserControl
internal/fleet/fleettest/fake.go Fake.PublishPort
internal/fleet/fleet_test.go     EnableBrowserControl and List
internal/image/image.go          BrowserPort, BrowserControlScript
internal/mcpserver/lifecycle.go  create_desktop browser_control, list_desktops bidi_url
internal/mcpserver/server_test.go
README.md                        one short section
```

Shared rules: no em or en dashes anywhere (code, comments, commit messages); `go build ./... && go vet ./... && go test ./...` must pass before each commit; commit messages are one plain sentence, a blank line, and your own Co-Authored-By line. Work in the worktree `~/Desktop/personal/sandbox-browser-control` on branch `browser-control`. Do not push. This repo is public: commit as `git -c user.email=89904835+CodeGeek04@users.noreply.github.com commit ...` so the noreply address is author and committer (this clone's own config has a personal address).

---

### Task 1: Port mappings in smolvm

**Files:**
- Modify: `internal/smolvm/client.go`
- Test: `internal/smolvm/client_test.go`

- [ ] **Step 1: Write the failing tests**

Add to `internal/smolvm/client_test.go`:
```go
func TestListParsesPortMappings(t *testing.T) {
	f := &runner.Fake{Results: []runner.Result{{Stdout: []byte(`[
	 {"name":"adf-a","state":"running","labels":{},"port_mappings":[{"guest":9222,"host":49152,"protocol":"tcp"}]},
	 {"name":"adf-b","state":"running","labels":{},"port_mappings":[]}
	]`)}}}
	ms, err := New("smolvm", f).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []PortMapping{{Host: 49152, Guest: 9222, Protocol: "tcp"}}
	if !reflect.DeepEqual(ms[0].PortMappings, want) {
		t.Fatalf("port mappings = %+v, want %+v", ms[0].PortMappings, want)
	}
	if len(ms[1].PortMappings) != 0 {
		t.Fatalf("second machine has port mappings: %+v", ms[1].PortMappings)
	}
}
```
and one case in the table of `TestCommandArgs` (the table that already holds "stop", "force stop" and "delete"):
```go
		{"publish port", func(c *Client) error { return c.PublishPort(ctx, "adf-a", 49152, 9222) },
			[]string{"machine", "update", "--error-format", "json", "--name", "adf-a", "-p", "49152:9222"}},
```
(If the table's test function has another name, add the case to the table that contains the "delete cascade" case.)

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/smolvm/`
Expected: FAIL to compile (`PortMapping` and `PublishPort` undefined).

- [ ] **Step 3: Implement**

In `internal/smolvm/client.go`, add the field to `Machine` (after `CreatedAt`):
```go
	PortMappings  []PortMapping     `json:"port_mappings"`
```
and below the `Machine` type:
```go
// PortMapping is a guest port published on this computer's loopback.
type PortMapping struct {
	Host     int    `json:"host"`
	Guest    int    `json:"guest"`
	Protocol string `json:"protocol"`
}
```
and below `Branch`:
```go
// PublishPort publishes a guest TCP port on host port `host` of this computer's loopback.
// It works on a running machine and applies at once.
func (c *Client) PublishPort(ctx context.Context, name string, host, guest int) error {
	_, err := c.machine(ctx, nil, "update", "--name", name, "-p", strconv.Itoa(host)+":"+strconv.Itoa(guest))
	return err
}
```

- [ ] **Step 4: Run the tests**

Run: `go test ./internal/smolvm/`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/smolvm
git commit -m "Read port mappings from smolvm and publish a port on a running machine"
```

### Task 2: Browser control in the fleet

**Files:**
- Modify: `internal/image/image.go`
- Modify: `internal/fleet/fleet.go`
- Modify: `internal/fleet/fleettest/fake.go`
- Test: `internal/fleet/fleet_test.go`

- [ ] **Step 1: Write the failing tests**

Add to `internal/fleet/fleet_test.go`:
```go
func TestEnableBrowserControlRestartsFirefoxAndPublishesAPort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	port, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if port != 49152 {
		t.Fatalf("port = %d, want 49152", port)
	}
	calls := strings.Join(rt.Calls(), "\n")
	if !strings.Contains(calls, "exec adf-a sh -c "+image.BrowserControlScript) {
		t.Fatalf("Firefox was not restarted with browser control:\n%s", calls)
	}
	if !strings.Contains(calls, "publish adf-a 49152:9222") {
		t.Fatalf("the port was not published:\n%s", calls)
	}
	ds, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(ds) != 1 || ds[0].BrowserPort != 49152 {
		t.Fatalf("List = %+v, want desktop a with browser port 49152", ds)
	}
}

func TestEnableBrowserControlTwiceKeepsThePort(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	next := 49152
	m.FreePort = func() (int, error) { next++; return next, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	first, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	second, err := m.EnableBrowserControl(ctx, "a")
	if err != nil {
		t.Fatal(err)
	}
	if first != second {
		t.Fatalf("ports %d then %d, want the same port", first, second)
	}
}

func TestEnableBrowserControlFailsWhenFirefoxDoesNotListen(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if len(argv) == 3 && argv[0] == "sh" && argv[2] == image.BrowserControlScript {
			return nil, errors.New("exit status 1")
		}
		return nil, nil
	}
	m := testManager(rt)
	m.FreePort = func() (int, error) { return 49152, nil }
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "browser control") {
		t.Fatalf("err = %v, want a browser control error", err)
	}
	if strings.Contains(strings.Join(rt.Calls(), "\n"), "publish") {
		t.Fatal("a port was published for a browser that is not listening")
	}
}

func TestEnableBrowserControlNeedsARunningDesktop(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	m := testManager(rt)
	if _, err := m.CreateDesktop(ctx, "a"); err != nil {
		t.Fatal(err)
	}
	rt.Machines["adf-a"].State = "stopped"
	if _, err := m.EnableBrowserControl(ctx, "a"); err == nil || !strings.Contains(err.Error(), "not running") {
		t.Fatalf("err = %v, want a not running error", err)
	}
}
```
(`ctx`, `errors`, `strings` and the `image` import already exist in this test file or its package; add any missing import.)

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/fleet/`
Expected: FAIL to compile (`FreePort`, `EnableBrowserControl`, `BrowserPort`, `image.BrowserControlScript` undefined).

- [ ] **Step 3: Implement**

In `internal/image/image.go`, after `ResetBrowserScript`:
```go
// BrowserPort is where Firefox listens for WebDriver BiDi inside a desktop with browser control.
const BrowserPort = 9222

// BrowserControlScript restarts Firefox with WebDriver BiDi on BrowserPort and fails unless it
// listens within 30 seconds. It is run in one desktop on request, never baked into the image:
// a browser with remote control on tells sites it is automated (navigator.webdriver is true).
// The page the desktop showed is lost.
const BrowserControlScript = `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 40 ]; do i=$((i + 1)); sleep 0.25; done
cd /tmp
DISPLAY=:1 setsid nohup firefox-esr --new-instance --remote-debugging-port 9222 >/tmp/firefox.log 2>&1 </dev/null &
i=0
until grep -q "WebDriver BiDi listening" /tmp/firefox.log 2>/dev/null || [ "$i" -ge 120 ]; do i=$((i + 1)); sleep 0.25; done
grep -q "WebDriver BiDi listening" /tmp/firefox.log`
```
This does not change `Version`: nothing in the image changes.

In `internal/fleet/fleet.go`:

1. Add to the `Runtime` interface:
```go
	PublishPort(ctx context.Context, name string, host, guest int) error
```
2. Add to the `Manager` struct (after `PauseUnsupported`):
```go
	// FreePort returns a free TCP port on this computer's loopback, for publishing a guest port.
	FreePort func() (int, error)
```
and `FreePort: freeLoopbackPort,` inside the `&Manager{...}` literal in `NewManager`.
3. Add the field to `Desktop`:
```go
	BrowserPort int // this computer's loopback port for the desktop's browser control, or 0
```
4. In `List`, fill it: change the append to
```go
		out = append(out, Desktop{Name: strings.TrimPrefix(mc.Name, DesktopPrefix), Machine: mc.Name, State: mc.State, BrowserPort: browserPort(mc)})
```
5. Add, below `CreateDesktop`:
```go
// EnableBrowserControl restarts Firefox in a running desktop with WebDriver BiDi on, publishes it
// on a free loopback port of this computer, and returns that port. Connect to
// ws://127.0.0.1:PORT/session with the header "Host: 127.0.0.1:9222": Firefox refuses any other
// Host. Calling it again restarts Firefox and keeps the port.
func (m *Manager) EnableBrowserControl(ctx context.Context, name string) (int, error) {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return 0, err
	}
	if mc.State != "running" {
		return 0, fmt.Errorf("desktop %q is %s, not running", name, mc.State)
	}
	if _, err := m.RT.Exec(ctx, mc.Name, nil, "sh", "-c", image.BrowserControlScript); err != nil {
		return 0, fmt.Errorf("start browser control in %q: %w", name, err)
	}
	if err := m.waitDesktopReady(ctx, mc.Name); err != nil {
		return 0, err
	}
	if port := browserPort(*mc); port != 0 {
		return port, nil
	}
	port, err := m.FreePort()
	if err != nil {
		return 0, fmt.Errorf("find a free port for browser control: %w", err)
	}
	if err := m.RT.PublishPort(ctx, mc.Name, port, image.BrowserPort); err != nil {
		return 0, fmt.Errorf("publish browser control of %q: %w", name, err)
	}
	return port, nil
}

// browserPort is the loopback port published for a machine's browser control, or 0.
func browserPort(mc smolvm.Machine) int {
	for _, p := range mc.PortMappings {
		if p.Guest == image.BrowserPort && (p.Protocol == "" || p.Protocol == "tcp") {
			return p.Host
		}
	}
	return 0
}

// freeLoopbackPort asks the system for a free port on 127.0.0.1. Another program could take it
// before smolvm does; publishing then fails and the caller can try again.
func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
```
Add `"net"` to the imports. `List` iterates `for _, mc := range ms` over values, so `browserPort(mc)` takes a value.

In `internal/fleet/fleettest/fake.go`, below `Branch`:
```go
// PublishPort implements fleet.Runtime.
func (f *Fake) PublishPort(_ context.Context, name string, host, guest int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("publish %s %d:%d", name, host, guest))
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("machine %s not found", name)
	}
	m.PortMappings = append(m.PortMappings, smolvm.PortMapping{Host: host, Guest: guest, Protocol: "tcp"})
	return nil
}
```

- [ ] **Step 4: Run every test**

Run: `go build ./... && go vet ./... && go test ./...`
Expected: PASS. If another type implements `fleet.Runtime` (the build says which), give it the same `PublishPort`.

- [ ] **Step 5: Commit**

```bash
git add internal/image internal/fleet
git commit -m "Let one desktop's Firefox be driven over WebDriver BiDi from this computer"
```

### Task 3: `browser_control` in create_desktop, `bidi_url` in list_desktops

**Files:**
- Modify: `internal/mcpserver/lifecycle.go`
- Test: `internal/mcpserver/server_test.go`

- [ ] **Step 1: Write the failing tests**

Add to `internal/mcpserver/server_test.go`:
```go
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
			BidiURL string `json:"bidi_url"`
		} `json:"desktops"`
	}
	b, _ := json.Marshal(list.StructuredContent)
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Desktops) != 1 || !strings.HasPrefix(out.Desktops[0].BidiURL, "ws://127.0.0.1:") || !strings.HasSuffix(out.Desktops[0].BidiURL, "/session") {
		t.Fatalf("list = %+v", out)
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
```
(Add `encoding/json` to the imports if the file lacks it.)

- [ ] **Step 2: Run them to see them fail**

Run: `go test ./internal/mcpserver/`
Expected: FAIL (`browser_control` is not accepted, or the text has no browser control line).

- [ ] **Step 3: Implement**

In `internal/mcpserver/lifecycle.go`:

1. `desktopInfo` gets:
```go
	BidiURL string `json:"bidi_url,omitempty"`
```
2. A new input type below `nameIn`:
```go
type createIn struct {
	Name           string `json:"name" jsonschema:"desktop name: 1 to 40 lowercase letters, digits or dashes"`
	BrowserControl bool   `json:"browser_control,omitempty" jsonschema:"also let this computer drive and watch the desktop's Firefox over WebDriver BiDi (for recording network requests and console messages). Sites can tell such a browser is automated. Connect to the reported ws URL with the header Host: 127.0.0.1:9222"`
}

func createName(in createIn) string { return in.Name }
```
3. Register create_desktop with it: replace `recorded(t, "create_desktop", nameOf, nil, t.createDesktop)` with `recorded(t, "create_desktop", createName, nil, t.createDesktop)`.
4. In `listDesktops`, fill the URL:
```go
	for _, d := range ds {
		info := desktopInfo{Name: d.Name, State: d.State}
		if d.BrowserPort != 0 {
			info.BidiURL = bidiURL(d.BrowserPort)
		}
		out.Desktops = append(out.Desktops, info)
	}
```
5. Replace `createDesktop` with:
```go
func (t *tools) createDesktop(ctx context.Context, req *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, any, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	start := time.Now()
	if err := t.ensureTemplate(ctx); err != nil {
		return nil, nil, err
	}
	if _, err := t.fleet.CreateDesktop(ctx, in.Name); err != nil {
		return nil, nil, err
	}
	note := fmt.Sprintf("created desktop %q in %s", in.Name, time.Since(start).Round(10*time.Millisecond))
	if in.BrowserControl {
		port, err := t.fleet.EnableBrowserControl(ctx, in.Name)
		if err != nil {
			// The desktop works without it; say so rather than leave a desktop the caller does not know about.
			return nil, nil, fmt.Errorf("created desktop %q, but browser control failed (delete it or use it without): %w", in.Name, err)
		}
		note += fmt.Sprintf("\nbrowser control: %s (send the header Host: 127.0.0.1:9222)", bidiURL(port))
	}
	return t.withScreenshot(ctx, in.Name, nil, 0, note)
}

func bidiURL(port int) string { return fmt.Sprintf("ws://127.0.0.1:%d/session", port) }
```

- [ ] **Step 4: Run every test**

Run: `go build ./... && go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 5: Commit**

```bash
git add internal/mcpserver
git commit -m "Offer browser control in create_desktop and report its URL in list_desktops"
```

### Task 4: README and a check on a real desktop

**Files:**
- Modify: `README.md`

- [ ] **Step 1: Document it**

Add a short section to `README.md` after the MCP tools section (match the README's headings):
```markdown
### Browser control (WebDriver BiDi)

`create_desktop` with `browser_control: true` restarts that desktop's Firefox with WebDriver BiDi on and publishes it on this computer's loopback. The reply and `list_desktops` give the URL, such as `ws://127.0.0.1:49152/session`. Send the header `Host: 127.0.0.1:9222` when you connect: Firefox refuses any other Host. Firefox allows one session at a time, so always end it with `session.end`. Sites can tell such a browser is automated (`navigator.webdriver` is true), so only ask for it when you need to record what the browser does. If the desktop is stopped and started again, Firefox comes back without browser control.
```

- [ ] **Step 2: Build a binary next to the installed one (do not replace it yet)**

Run: `go build -o /tmp/adf-browser-control ./cmd/adf && /tmp/adf-browser-control --version`
Expected: a version line.

- [ ] **Step 3: Check on a real desktop**

This creates one desktop named `bc-check` on this Mac and deletes it at the end. It does not restart adf, the template or any other desktop.

```bash
cat > ~/Desktop/personal/adf-platform/apps/worker/bc-check.mjs <<'EOF'
import { Client } from "@modelcontextprotocol/sdk/client/index.js";
import { StdioClientTransport } from "@modelcontextprotocol/sdk/client/stdio.js";
import WebSocket from "ws";
const c = new Client({ name: "bc-check", version: "0" });
await c.connect(new StdioClientTransport({ command: "/tmp/adf-browser-control", args: ["mcp"] }));
try {
  const r = await c.callTool({ name: "create_desktop", arguments: { name: "bc-check", browser_control: true } });
  const line = r.content.find((x) => x.type === "text").text;
  console.log(line);
  const url = /ws:\/\/127\.0\.0\.1:\d+\/session/.exec(line)[0];
  const ws = new WebSocket(url, { headers: { Host: "127.0.0.1:9222" } });
  await new Promise((ok, no) => { ws.on("open", ok); ws.on("error", no); });
  const reply = new Promise((ok) => ws.once("message", (d) => ok(JSON.parse(String(d)))));
  ws.send(JSON.stringify({ id: 1, method: "session.new", params: { capabilities: {} } }));
  const s = await reply;
  console.log("browser:", s.result.capabilities.browserName, s.result.capabilities.browserVersion);
  ws.send(JSON.stringify({ id: 2, method: "session.end", params: {} }));
  ws.close();
} finally {
  await c.callTool({ name: "delete_desktop", arguments: { name: "bc-check" } });
  await c.close();
}
EOF
cd ~/Desktop/personal/adf-platform/apps/worker && node bc-check.mjs; rm bc-check.mjs
```
(The script sits in the platform's worker folder because Node resolves `@modelcontextprotocol/sdk` and `ws` from the script's own folder; `ws` is added there by the platform's plan 2b, Task 2, which comes before this check. The script is deleted right after; do not commit it.)
Expected: the create line with `browser control: ws://127.0.0.1:NNNNN/session`, then `browser: firefox 153.x`. Then `adf ls` shows no `bc-check`.

- [ ] **Step 4: Commit**

```bash
git add README.md
git commit -m "Document browser control"
```

- [ ] **Step 5: Stop for the owner**

Do not push, merge, tag or install. Report: the branch, the commits, the test output, and the check's output. Installing the new binary as `~/.local/bin/adf` changes the adf every session on this Mac uses, so the owner decides when. (Desktops and the template are untouched by installing; only new `adf mcp` processes use the new binary.)

---

## Notes

- **Conflicts with `os-catalog`:** that branch changes `create_desktop` (an `os` argument) and the image package layout. When both land, browser control applies to the Debian entry; an Ubuntu entry with Chrome needs its own restart script (Chrome takes `--remote-debugging-port` too and speaks BiDi through chromium-bidi or CDP).
- **Automation prefs:** Firefox started with remote control applies "recommended" automation prefs (for example the popup blocker off). Setting `remote.prefs.recommended` to false would keep normal prefs but needs a fixed profile with a `user.js`. Left as is until a test shows it matters.
- **Stop and start:** a stopped desktop that starts again runs `desktop-start`, which starts Firefox without remote control while the port stays published. Callers that need it again call create with a new desktop.
