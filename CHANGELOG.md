# Changelog

Notable changes to adf, newest first. Downloads for each release are on
[GitHub Releases](https://github.com/CodeGeek04/agent-desktop-fleet/releases).

## v0.2.2 (2026-12-21)

### Fixed

- `adf ls` keeps its columns lined up when a desktop has no title. In v0.2.1 a row without a title
  pushed the OS column out of line for the rows around it.

## v0.2.1 (2026-12-21)

Give each desktop a title and a description for people, and let adf pick its ID.

### Added

- **Titles and descriptions.** A desktop can have a title, such as "Checkout test, user 2" (one
  line, at most 80 characters), and a description (at most 255). Neither may hold control
  characters or invisible formatting characters such as direction marks and zero-width spaces.
  Titles may repeat; the name stays the desktop's unique ID, which every tool uses. Give them with
  `title` and `description` in the MCP tool `create_desktop`, `--title` and `--description` on
  `adf create`, or the console's create form.
- **Change them at any time,** without waking the desktop: the new MCP tool `edit_desktop`,
  `adf edit NAME --title T --description D` (an empty value removes one), or Edit in the console,
  which uses a new `PATCH /api/desktops/NAME` endpoint.
- **Automatic IDs.** Leave out the name and adf picks a free ID such as `d-7f3a2c1b`:
  `create_desktop` without `name`, `adf create` with no names, or the console's create form with
  the ID left empty. The reply, the output or the console states the ID.
- Titles and descriptions show in `list_desktops` (as `title` and `description`), in a TITLE
  column at the end of `adf ls`, and in the console, where each desktop shows its title, its ID
  smaller and its description as a muted line.

### Changed

- Save and restore keep a desktop's title and description: `adf save` writes them into the
  desktop as `/etc/adf-meta.json` just before the checkpoint, and `adf restore` reads them back. A
  copy saved by an older adf restores with no title.
- `adf ls` has a new last column, TITLE. Scripts that read its columns by position still find
  NAME, STATE and OS where they were.
- `adf restore` picks an ID when the file name is taken (a second copy) or is not a valid ID,
  instead of failing. `--name` still chooses one.
- The MCP server instructions and the adf skill tell agents to give each desktop a title and leave
  out the name, and the action tools describe `desktop` as the ID that `create_desktop` returned.
- After upgrading, restart running `adf mcp` and `adf console` processes to get `edit_desktop` and
  the console's new fields.

## v0.2.0 (2026-12-20)

Pick the OS of each desktop, and let a program on your computer follow what a desktop's browser
does.

### Added

- **Choose the OS of each desktop.** Debian 13 with openbox and Firefox ESR stays the default, and
  Ubuntu 26.04 with Xfce and Google Chrome is new. Pick it with `os` in the MCP tool
  `create_desktop`, `--os` on `adf create` and `adf init`, the OS picker in the console, or `os` in
  a Cua create request. `adf os` lists the choices and the state of each template ([#23]).
  Measured on an Apple M5:
  - the first Ubuntu template build took 4 min 48 s;
  - an Ubuntu desktop took 0.7 to 6 s from a running template, and 6.4 to 6.7 s from a stopped
    one;
  - 60 s after create, a Debian desktop used 79 MB of host memory and an Ubuntu desktop 308 MB.
- The OS shows wherever desktops are listed: `adf ls`, `list_desktops`, and a badge on each desktop
  in the console. `adf status` and `fleet_status` also report each template's state ([#23]).
- Each OS keeps its own template. A prebuilt Ubuntu image is published as `image-ubuntu-v1`, and
  `ADF_IMAGE_UBUNTU` overrides it as `ADF_IMAGE` does for Debian. Google Chrome is installed on
  your computer when the Ubuntu template is finished, never shipped in a published image ([#23]).
- **Browser control over WebDriver BiDi** (Debian, Firefox). `create_desktop` with
  `browser_control: true` returns a `ws://127.0.0.1:PORT/session` URL, also shown by
  `list_desktops` as `bidi_url`. A program on your computer can then record network requests and
  console messages and see the element under the pointer. It adds about 4 to 5 s to a create.
  Know the limits: the URL has no password, Firefox allows one session at a time, sites can tell
  the browser is automated, it ends after a stop and start, and such a desktop cannot be paused or
  saved. It is MCP only, and Ubuntu does not offer it yet.
- **Quiet screenshots.** `screenshot` with `quiet: true` keeps a recorder's frames out of the
  console's activity feed. They still count as activity, so a recorded desktop is not paused for
  being idle.

### Changed

- Save and restore keep a desktop's OS ([#23]).
- Templates other than Debian's stop after `ADF_IDLE_PAUSE` without a new desktop. Their desktops
  keep running, and the next new desktop starts the template again in a few seconds ([#23]).
- Clearer MCP tool texts: `create_desktop` and the server instructions list the OS choices,
  `create_desktop` and `fleet_status` say when a first create takes minutes, `list_desktops`
  mentions paused desktops, and `browser_control` tells agents to leave it off unless a program
  will connect ([#23]).
- Desktop names starting with `template-` are reserved for templates ([#23]).
- After upgrading, restart running `adf mcp`, `adf console` and `adf cua-server` processes: older
  ones still drive Ubuntu desktops, but wait for a Firefox window when they wake a stopped one.

### Fixed

- Names are checked before any slow template work, so a bad name fails at once instead of after a
  template build ([#23]).
- Provisioning recovers from an interrupted build: a template whose package setup finished skips
  it on the next try, two adf processes no longer run the setup at the same time, and a finished
  template is written to disk before it is used ([#23]).

## v0.1.3 (2026-12-17)

- **Save and restore.** `adf save` writes a desktop, memory and open windows included, to one
  `.checkpoint` file, and `adf restore` continues it here or on another computer with the same CPU
  type. With `--store DIR`, each copy stores only what DIR does not already hold ([#22]).
- Desktops pause on Linux with smolvm 1.38 or newer, and `adf doctor` warns when smolvm is older
  ([#22]).
- `adf` commands run in a terminal show up in the console, marked CLI, and count as activity
  ([#22]).
- After a smolvm upgrade, adf restarts a template an older smolvm started, and `adf rm` removes a
  desktop even when it will not stop cleanly ([#22]).
- The README invites teams to book a call about agent testing ([#19]).

## v0.1.2 (2026-11-28)

- **`adf cua-server`** serves the Cua Cloud API, so code written for Cua Cloud runs on adf desktops
  ([#18]).
- The console samples desktop CPU and memory only while someone has it open ([#17]).

## v0.1.1 (2026-11-27)

- **Claude Code plugin** with the adf skill, which teaches agents to run desktops in parallel within
  the computer's limits ([#15]).
- `adf skill install` copies the skill into Codex, Cursor, Gemini CLI and the other agents it finds
  ([#16]).
- The demo checks the Claude login first, clears leftover desktops, and says how to pick a Claude
  profile ([#13], [#14]).

## v0.1.0 (2026-11-27)

The first release.

- **The `adf` CLI:** sandboxed Linux desktops as smolvm microVMs branched from a warm template,
  with computer actions: screenshot, click, move, drag, scroll, type, key, cursor and exec ([#1]).
- **An MCP server** over stdio or token-protected HTTP, so any agent can create, drive and delete
  desktops ([#2]). `fleet_status`, memory limits and automatic pausing of idle desktops keep the
  computer within its room; on Linux, desktops stop instead of pausing until smolvm can resume
  them ([#4], [#6]).
- **A web console:** every desktop live, the agents' activity, and takeover with your own mouse and
  keyboard ([#3], [#5]).
- **A one-line install:** release downloads, an installer, a Homebrew formula and a prebuilt
  desktop image ([#8], [#9]). Firefox reads its settings from a policy, which uses 18% less memory
  per desktop ([#11]).
- **A live demo:** real Claude Code agents working in parallel, watched in the console ([#10],
  [#12]).

[#1]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/1
[#2]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/2
[#3]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/3
[#4]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/4
[#5]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/5
[#6]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/6
[#8]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/8
[#9]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/9
[#10]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/10
[#11]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/11
[#12]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/12
[#13]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/13
[#14]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/14
[#15]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/15
[#16]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/16
[#17]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/17
[#18]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/18
[#19]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/19
[#22]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/22
[#23]: https://github.com/CodeGeek04/agent-desktop-fleet/pull/23
