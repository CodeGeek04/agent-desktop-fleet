# adf: a fleet of desktops for AI agents

**Your AI agents each get a real Linux desktop, ready in about a second, and you watch them all
work live.**

https://github.com/user-attachments/assets/2ab670bf-780c-468c-a540-9e14d5c19c3b

adf runs many lightweight, sandboxed Linux desktops side by side on your own computer, gives any
agent the tools to use them over MCP, and puts every screen on one live console where you can step
in. adf is infrastructure only: desktop lifecycle, computer-use tools and a console. Bring your
own agent.

> **What's new in v0.2.1:** give each desktop a [title and a description](#titles-and-ids) that
> people see in the console, and let adf pick its ID. v0.2.0 added the choice of OS (Debian with
> Firefox, or Ubuntu 26.04 with Google Chrome) and browser control for recorders. See the
> [changelog](CHANGELOG.md).

- **Many desktops in parallel.** Each desktop is a [smolvm](https://github.com/smol-machines/smolvm)
  microVM with a 1280x800 screen, copied from a running template: it starts in about a second,
  shares the template's memory until it changes it, and idles at 0.1% of one core.
- **[Debian, or Ubuntu with Chrome](#choose-the-os).** Debian with Firefox by default, or Ubuntu
  26.04 with Xfce and Google Chrome with `--os ubuntu`.
- **[Watch and take over](#watch-and-take-over-the-console).** One page shows every desktop live
  with the latest agent action. Press "Take control" for a login, a captcha or a payment, then
  hand it back.
- **[Save a desktop, restore it anywhere](#save-a-desktop-and-restore-it-anywhere).** `adf save`
  puts a desktop, memory and open windows included, in one file that `adf restore` continues here
  or on another computer.
- **[Browser control for recorders](#browser-control-for-recorders-webdriver-bidi).** Ask for a
  WebDriver BiDi URL and record a desktop's network requests and console messages from your own
  program.
- **[Works with any MCP agent](#use-with-your-coding-agent).** A Claude Code plugin, plus a skill
  and MCP setup for Codex, Cursor, Gemini CLI, GitHub Copilot, OpenCode and more.
- **[Cua compatible](#coming-from-cua-cloud).** `adf cua-server` serves the Cua Cloud API, so Cua
  code runs on adf desktops after changing a few environment variables.

Status: early development. Tested on macOS (Apple silicon) and Linux (KVM).

> **Want AI agents to test your app?** I'm looking for a few teams to set this up with: agents
> test your web or desktop app on adf desktops from test cases written in plain English, and
> report each bug with steps and screenshots.
> [Book a 20-minute call](https://calendly.com/shivammittal2124/meeting-with-shivam).

## Install

```sh
curl -fsSL https://raw.githubusercontent.com/CodeGeek04/agent-desktop-fleet/main/install.sh | sh
```

The script installs `adf` to `~/.local/bin` (it checks the published SHA-256) and installs smolvm
if it is missing. Or with Homebrew:

```sh
brew tap CodeGeek04/adf https://github.com/CodeGeek04/agent-desktop-fleet
brew install CodeGeek04/adf/adf
```

Supported: Apple silicon Macs, and Linux on x86_64 or arm64 with KVM (bare metal, or a cloud VM
with nested virtualization). The binaries are not notarized; installs through the script or
Homebrew are not quarantined, but if you download an archive in a browser, clear the quarantine
flag with `xattr -d com.apple.quarantine adf`.

## Quick start

```sh
adf doctor                    # checks smolvm and hardware virtualization
adf init                      # gets the Debian template ready (downloads a prebuilt image once)
adf create a b                # two Debian desktops with Firefox
adf create shop --os ubuntu   # an Ubuntu desktop with Google Chrome; adf os lists the choices
adf edit shop --title "Checkout test, user 2"   # a title for people; the name stays its ID
adf key a ctrl+l && adf type a "example.com" && adf key a Return
adf screenshot a              # writes a.png
adf console                   # watch them all live in your browser
adf rm a b shop
```

## Choose the OS

| `--os` | Desktop | Browser |
|---|---|---|
| `debian` (default) | Debian 13, openbox | Firefox ESR |
| `ubuntu` | Ubuntu 26.04, Xfce | Google Chrome |

Pass `--os` to `adf create` or `adf init`, `os` to the MCP tool `create_desktop` or to a Cua
create request, or pick it in the console, which marks each desktop with an OS badge. `adf os`
lists the choices with the state of each template, and `adf ls` shows each desktop's OS.

- **One template per OS.** The first desktop of an OS builds its template, which takes a few
  minutes (the first Ubuntu build took 4 min 48 s on an Apple M5); `adf init --os ubuntu` does it
  ahead of time. The Ubuntu template starts from a prebuilt image (`image-ubuntu-v1`), and adf
  installs Google Chrome on your computer as it finishes the template, because Chrome may not be
  redistributed in a published image.
- **Fast after that.** On an Apple M5 an Ubuntu desktop took 0.7 to 6 s from a running template.
  The Debian template stays running; other templates stop after `ADF_IDLE_PAUSE` without a new
  desktop. Their desktops keep running, and the next new desktop starts the template again (6.4
  to 6.7 s measured for Ubuntu).
- **Memory.** Measured 60 s after create, a Debian desktop used 79 MB of host memory and an Ubuntu
  desktop 308 MB, so plan for an Ubuntu desktop to need a few hundred MB more than the Debian
  numbers under "Room and limits".
- **Downloads.** Chrome runs as the user `adf` and saves downloads to `/home/adf/Downloads`;
  Firefox on Debian saves them to `/root/Downloads`.
- **Save and restore keep a desktop's OS.**
- **Browser control** (see below) works only on Debian, with Firefox, for now.
- **After upgrading adf**, restart running `adf mcp`, `adf console` and `adf cua-server`
  processes: older ones wait for a Firefox window when they wake a stopped Ubuntu desktop.

## Titles and IDs

A desktop's name is its ID (such as `a`, `shop` or `d-7f3a2c1b`): unique, fixed, and what every
command and tool uses. Leave it out and adf picks a free one and prints it. A desktop can also have
a title and a description, free text for people. The console and `list_desktops` show both;
`adf ls` shows the title.

```sh
adf create --title "Checkout test, user 2"           # prints the ID adf picked, such as d-7f3a2c1b
adf edit d-7f3a2c1b --description "Pays with the test card"
adf edit d-7f3a2c1b --title ""                       # an empty value removes it
```

- A title is one line of at most 80 characters, a description at most 255. Neither may hold
  control characters or invisible formatting characters such as direction marks and zero-width
  spaces (the joiners inside emoji such as families are fine). Titles may repeat.
- They change in any state without waking the desktop: `adf edit`, the MCP tool `edit_desktop`, or
  Edit in the console.
- Agents give them too: `create_desktop` takes `title` and `description`, and without `name` its
  reply states the ID it picked.
- Save and restore keep them (see below).

## Use with your coding agent

adf works with any MCP client. Two pieces make an agent good at it: the **MCP tools** (`adf mcp`)
and the **adf skill**, which teaches the agent to split a task across desktops, stay within your
computer's limits, run desktops in parallel, hand you control for logins or payments, and delete
its desktops afterwards.

**Claude Code: install the plugin** (skill and MCP tools together):

```
/plugin install adf --marketplace CodeGeek04/agent-desktop-fleet
```

Then ask in plain words, for example: "Use adf desktops to compare a long weekend in Seattle, San
Diego or Las Vegas: flights, hotels and things to do." The plugin starts `adf mcp`, so `adf` must
be on your PATH. If you added the server with `claude mcp add` before, remove that copy with
`claude mcp remove adf`.

**Codex, Cursor, Gemini CLI, GitHub Copilot, OpenCode, Amp, Goose, Windsurf, Cline, Kiro:**

```sh
adf skill install            # copies the skill into every agent it finds (--dry-run to preview)
```

Or with the `skills` CLI: `npx skills add CodeGeek04/agent-desktop-fleet --skill adf-desktops`.
Then add the MCP server (`adf skill install` prints the right command for each agent it finds):

| Agent | Command |
|---|---|
| Claude Code | `claude mcp add --scope user adf -- "$(command -v adf)" mcp` |
| Codex | `codex mcp add adf -- "$(command -v adf)" mcp` |
| Gemini CLI | `gemini mcp add -s user adf "$(command -v adf)" mcp` |
| GitHub Copilot CLI | `copilot mcp add adf -- "$(command -v adf)" mcp` |
| OpenCode | `opencode mcp add adf --global -- "$(command -v adf)" mcp` |
| Cursor and other JSON configs | `{ "mcpServers": { "adf": { "command": "/absolute/path/to/adf", "args": ["mcp"] } } }` |

Without the skill, agents still get short guidance from the server's own MCP instructions.

`adf mcp` serves these tools: `create_desktop`, `list_desktops`, `edit_desktop`,
`delete_desktop`, `start_desktop`, `pause_desktop`, `fleet_status`, `screenshot`, `click`,
`move_mouse`, `drag`, `scroll`, `type_text`, `press_key`, `cursor_position` and `run_command`.
`create_desktop` takes an optional `title` and `description` and, without `name`, picks the
desktop's ID; `edit_desktop` changes the title and description later. Actions return a screenshot
of the result by default, and an action on a paused or stopped desktop wakes it.
Remote clients can use streamable HTTP with a bearer token:

```sh
ADF_MCP_TOKEN=change-me adf mcp --http 127.0.0.1:7400   # endpoint: http://127.0.0.1:7400/mcp
```

### One desktop per MCP connection

For a chat that should not have access to the whole fleet, configure a dedicated stdio server with
command `adf` and arguments `["mcp", "--isolated"]`. Start a **separate process per chat**. Clients
that share one MCP process across chats also share its desktop; do not register an unrestricted
`adf mcp` server alongside it if desktop access needs to be scoped.

The client calls `create_desktop` with `{}` (or with an optional `title`, `description` and `os`)
and uses the returned desktop ID with the screenshot, pointer, and keyboard tools. Creation is lazy,
reuses the warm template, and returns the same desktop on repeated calls. Warm the template with
`adf init` (or `adf init --os ubuntu`) before starting chats if the first template download would
exceed the client's tool timeout. If chats start together on a fresh fleet,
only one ADF process prepares the shared template at a time; the others wait before branching
their own desktops. Use the same user environment and smolvm state directory for processes that
share a fleet. The scoped server rejects any other desktop ID and does not expose fleet discovery,
lifecycle (edit, pause, start, delete), browser control, or guest shell tools, and it does not run
the idle pauser. It deletes its
desktop on a normal disconnect. If the process is forcibly killed, the host operator can remove a
leftover `session-…` desktop with `adf rm`.

This scopes the MCP connection, not host permissions. The host operator can still inspect the
desktop in `adf console`. Do not give the chat a host shell, an unrestricted MCP or Cua endpoint,
or other access to the local fleet if it must remain within its desktop. Native Windows
virtualization is not supported by this mode.

## Browser control for recorders (WebDriver BiDi)

Screenshots show what an agent saw. Browser control shows what the browser did: a program on your
computer can follow a desktop's Firefox over WebDriver BiDi, record its network requests and
console messages, and find the element under the pointer. Ask for it when you create the desktop,
with the MCP tool `create_desktop`:

```json
{ "name": "rec", "browser_control": true }
```

adf restarts that desktop's Firefox with WebDriver BiDi on, which adds about 4 to 5 s to the
create, and publishes it on this computer's loopback. The reply and `list_desktops` (as
`bidi_url`) give the URL, such as `ws://127.0.0.1:49152/session`. Send the header
`Host: 127.0.0.1:9222` when you connect: Firefox refuses any other Host. A browser's built-in
WebSocket cannot set it; Node's `ws` package can:

```js
import WebSocket from "ws";

const ws = new WebSocket("ws://127.0.0.1:49152/session", { headers: { Host: "127.0.0.1:9222" } });
const send = (id, method, params = {}) => ws.send(JSON.stringify({ id, method, params }));
const events = ["network.beforeRequestSent", "log.entryAdded"];
ws.on("open", () => send(1, "session.new", { capabilities: {} }));
ws.on("message", (data) => {
  const msg = JSON.parse(String(data));
  if (msg.id === 1) send(2, "session.subscribe", { events });
  else if (msg.id === 3) ws.close();
  else console.log(msg); // requests and console messages as they happen
});
setTimeout(() => send(3, "session.end"), 60_000); // record for a minute, then end the session
```

Know the limits before you turn it on:

- **No password.** Any program or user on this computer can connect to the URL and control that
  browser, including sites signed in there. Use it only on a computer you trust.
- **One session at a time.** Firefox allows one, so always end it with `session.end`. A client
  that exits without `session.end` blocks new sessions until Firefox restarts.
- **Sites can tell.** Firefox shows a striped address bar while it is remote controlled, uses
  automation defaults such as allowing popups, and reports `navigator.webdriver` as true. Ask for
  browser control only when a program will record what the browser does; the screenshot and
  action tools do not need it.
- **It ends after a stop and start.** The URL also stops working after a client exits without
  `session.end`, or when Firefox is closed and reopened inside the desktop (it comes back without
  remote control). Create a new desktop with `browser_control` to get it back.
- **No pausing or saving.** smolvm cannot resume such a desktop, so it cannot be paused or saved,
  and idle pausing leaves it running: delete it when you are done.
- **MCP and Debian only.** `adf create`, the console, the Cua API and `adf mcp --isolated` do not
  offer it, and Ubuntu desktops do not offer it yet.

A recorder that takes a screenshot every second can pass `quiet: true` to `screenshot` to keep
those frames out of the console's activity feed. They still count as activity, so a desktop being
recorded is not paused for being idle.

## Watch and take over: the console

```sh
adf console
```

Opens a local page with every desktop live, its title (with its ID smaller) and description, its
OS, CPU and memory, and the latest agent action. A desktop's border turns amber while an agent acts
on it. Click a desktop to watch it closely, follow its activity feed, or press "Take control" to
use your own mouse and keyboard on it. You can also create desktops there, with a title,
description, OS and an optional ID, and change a desktop's title and description with Edit. Agent
actions from every `adf mcp` process (for example, each Claude Code session) and every `adf`
command run in a terminal (marked CLI) show up as they happen. The page is served on 127.0.0.1
only, and the link it prints carries a one-time token.

## Save a desktop and restore it anywhere

```sh
adf save shop                  # writes shop.checkpoint: memory, open windows and files
adf rm shop                    # nothing left running, nothing using memory or CPU
adf restore shop.checkpoint    # continues where it was saved, here or on another computer
```

A saved desktop is a single file you can keep, copy or move. `adf restore` continues it with the
same windows, programs, memory, OS, title and description, on any computer with adf and the same
CPU type (a copy from an Apple silicon Mac also restores on arm64 Linux, but not the other way
round, and not between arm64 and x86_64). The restored desktop is named after the file; when that
name is taken (a second copy) or is not a valid ID, adf picks an ID and prints it, and `--name`
chooses one. A copy saved by an adf older than v0.2.1 restores with no title.

Saving a running desktop pauses it for about half a second; a paused or stopped desktop is woken
for the save and put back as it was. On an Apple M5 a copy is about 700 to 800 MB and takes 2 to
3 s, and a restore takes about 4 s. Desktops share most of their contents, so with
`--store DIR` each copy reuses what DIR already holds: there, a second desktop added 125 MB.

```sh
adf save shop --store ~/saved -o ~/saved/shop.checkpoint   # a directory, on the same disk as ~/saved
```

A paused desktop (`adf pause`) also uses no memory or CPU, but its saved state stays with this
computer's smolvm; `adf save` makes the copy you can take elsewhere.

## Coming from Cua Cloud

Cua Cloud, the hosted sandboxes of [trycua/cua](https://github.com/trycua/cua), shut down on 18
October 2026. `adf cua-server` serves the same API for adf desktops, so code written for Cua Cloud
runs after changing environment variables:

```sh
adf cua-server      # serves http://127.0.0.1:8000 and prints a token and these variables
```

**cua-computer 0.5.19**, with `Computer(os_type="linux", provider_type="cloud", name="a")`. Create
the desktop first (`adf create a`), then set:

```sh
export CUA_API_KEY=TOKEN
export CUA_API_BASE=http://127.0.0.1:8000       # the /v1/vms API
export CUA_API_BASE_URL=http://127.0.0.1:8000   # the commands
```

Set them before Python starts, because cua-computer reads `CUA_API_BASE` on import. Releases
before 0.5.19 cannot be pointed at another server this way, so upgrade to 0.5.19.

**cua-sandbox 0.8.0 or earlier**, with `Sandbox.create`, `Sandbox.ephemeral` or `Sandbox.connect`:

```sh
export CUA_API_KEY=TOKEN
export CUA_BASE_URL=http://127.0.0.1:8000
```

`Sandbox.ephemeral(Image.linux())` creates a desktop named `cua-` and six random characters and
deletes it at the end of the block. A `~/.cua/credentials` file takes priority over `CUA_API_KEY`.

Requests name their desktop with `X-Container-Name`, which both clients send, or with a `/d/NAME/`
base URL; with a single desktop no name is needed. Every command appears in `adf console` as a Cua
agent action, and a paused or stopped desktop wakes on the next command. On an address other than
127.0.0.1, set the token with `--token` or `ADF_CUA_TOKEN`: the server refuses to start without one.

Supported: screenshots (PNG and JPEG), clicks, mouse button down and up, drags, scrolling,
typing, keys and hotkeys, key down and up, `run_command` with a timeout, the file commands, and
the `/v1/vms` calls to create, list, start, stop, suspend, restart and delete. Not supported:
Windows and macOS sandboxes, the current Cua SDK (`cua-sandbox` 0.9.0 and later, which cannot
reach this API), the WebSocket API (used by cua-computer before 0.4 and the TypeScript SDK),
clipboard, window management, `launch` and `open`, terminals (PTY) and `/playwright_exec`. Sizes
and regions in create requests are ignored: every desktop is 1280x800. `os` may be `linux`
(Debian) or an adf OS such as `ubuntu`. Run `adf init --os ubuntu` before the first Ubuntu
create: building a template takes longer than Cua clients wait for a new VM.

## Demo

```sh
scripts/demo.sh     # needs the Claude Code CLI; about $1 with Sonnet
```

Four Claude Code agents work at once, each on its own desktop, while the console shows them:

- `qa-problem` and `qa-error` test a demo shop ([saucedemo.com](https://www.saucedemo.com), made
  for test automation) under two test accounts and report the bugs they find.
- `office` looks up data on Wikipedia, then builds a table with a `SUM` formula and a chart in
  LibreOffice Calc, a native Linux app the script installs first.
- `shop` buys a backpack but stops at the final button. Take control of it in the console and
  press Finish yourself; the agent notices and confirms the order.

In a test run they found 5 and 6 real bugs, built the spreadsheet, and confirmed the human's
order, in 42 to 83 s each, for $0.97 in total.

## Room and limits

`adf status` shows free memory, desktops by state, each template's state, the limits and how many
more desktops fit. Agents get the same from the `fleet_status` tool.

Measured on an Apple M5 with 24 GB:

| | CPU | Host memory | Disk |
|---|---|---|---|
| Idle desktop | 0.1% of one core | 200 to 450 MB | about 10 MB |
| Paused desktop | none | none | about 450 MB |

A desktop is created in 0.5 to 1 s, pauses in about 6 s and resumes in 2 to 3 s with its windows
intact. Desktops with no activity for 10 minutes are paused automatically; the next action
resumes them. A new or waking desktop is refused, with advice, when it would leave the computer
short of memory.

On Linux (an AWS c8i.4xlarge with nested virtualization) desktops share even more memory, about
72 MB of host memory each. Pausing on Linux needs smolvm 1.38 or newer: older versions cannot
resume a paused desktop ([smolvm#2477](https://github.com/smol-machines/smolvm/issues/2477)), so
with them pausing stops the desktop instead (files kept, windows closed) and idle desktops keep
running. `adf doctor` says when smolvm is too old.

Before upgrading smolvm, stop or remove running desktops (`adf ls`, `adf stop NAME`): a newer
smolvm cannot reach desktops an older one started. adf restarts its template by itself.

| Variable | Default | Meaning |
|---|---|---|
| `ADF_RESERVE_MB` | 2048 | memory always kept free for the computer itself |
| `ADF_DESKTOP_MB` | 512 | memory budgeted per desktop |
| `ADF_MAX_DESKTOPS` | none | hard cap on running desktops |
| `ADF_IDLE_PAUSE` | 10m | pause desktops idle this long, and stop templates other than Debian unused this long; `0` turns both off |
| `ADF_PAUSE` | unset | set to `1` to pause on Linux even with a smolvm older than 1.38 |
| `ADF_IMAGE` | prebuilt | `build` builds the Debian template from `debian:trixie-slim`; a URL or file uses that image |
| `ADF_IMAGE_UBUNTU` | prebuilt | the same for the Ubuntu template (`build` uses `ubuntu:26.04`) |

## Build from source

Requires Go 1.25 and smolvm 1.38 or newer.

```sh
go build -o bin/adf ./cmd/adf
go test ./...                                                      # unit tests
go test -tags integration -timeout 20m ./tests/integration/ -v    # needs smolvm and KVM or Apple silicon
```

Releases: push a `vX.Y.Z` tag to build archives, publish them and update `Formula/adf.rb`. Push an
`image-vN` tag (matching `image.Debian.Version`) to publish the prebuilt Debian desktop image, or
`image-NAME-vN` (such as `image-ubuntu-v1`, matching `image.Ubuntu.Version`) for another OS.
Changes for each release are in [CHANGELOG.md](CHANGELOG.md).

## Repository layout

- `cmd/adf`, `internal/`: the `adf` CLI, MCP server, web console and Cua-compatible server
- `install.sh`, `scripts/`, `Formula/`: installer, release build and Homebrew formula
- `skills/`: the adf skill (`adf skill install` embeds it); `plugin/`, `.claude-plugin/`: the Claude Code plugin
- `docs/superpowers/`: design specs and implementation plans
- `reports/`, `research_notes/`, `spike/`: research and the runtime evaluation behind the design

License: Apache-2.0 (see `LICENSE`).
