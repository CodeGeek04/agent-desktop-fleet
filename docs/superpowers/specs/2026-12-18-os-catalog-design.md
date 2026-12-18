# OS catalog: Ubuntu desktops alongside Debian

Date: 2026-12-18
Status: design approved in brainstorming, ready for an implementation plan

## Context

adf is the standalone sandboxing repo. A separate QA application will be built on top of it.
Support for more operating systems is split into sub-projects, built in this order:

1. Foundation and Linux variants (this spec): a catalog of desktop environments, with Ubuntu as
   the second entry next to today's Debian.
2. Android, local only.
3. Windows, local only.
4. macOS, local only.

A hosted service would offer Linux variants only, so this catalog is also what hosting builds on.

## Goals

- Choose the OS per desktop: `adf create shop --os ubuntu`. Debian stays the default, so existing
  users, scripts and agents see no change.
- Ubuntu desktops behave like Debian ones:
  - about 1 s to create from a warm template
  - the same screen size and actions
  - pause and resume, save and restore, and idle pausing
  - capacity checks and the activity log
- Adding the next Linux entry (for example Fedora) takes new scripts and one catalog entry. Later
  sub-projects have a place to plug in.

## Non-goals

- Choosing the distro, desktop and browser separately. Each entry is one fixed combination.
- Entries other than Ubuntu in this round.
- Android, Windows and macOS (later sub-projects).
- Changing the Debian image. It keeps image version 4 and its published release asset, with no
  rebuild.
- Memory budgets per OS (see "Templates and memory").
- Screen sizes other than 1280x800.

## What users see

### CLI

- `adf create NAME... [--os OS]`: the default is `debian`. An unknown OS is an error that lists the
  catalog.
- `adf ls` gains an OS column.
- `adf init [--os OS]` builds and warms that entry's template.
- `adf os` (new) lists the catalog: name, a one-line summary (distro, desktop, browser) and the
  template's state (`missing`, `stopped` or `running`).
- `adf status` also lists each template's state.
- The `create_desktop` activity event records the OS as its detail.

### MCP

- `create_desktop` takes an optional `os`: an enum of catalog names, defaulting to `debian`. Its
  description lists the entries instead of promising Firefox.
- In `list_desktops`, each desktop carries `os`.
- `fleet_status` adds a `templates` list with each entry's state.
- The server instructions describe the entries instead of saying "Firefox".

### Console

- The new-desktop form has an OS picker.
- Each desktop tile shows an OS badge.
- `POST /api/desktops` accepts `{"name": "...", "os": "..."}`, and `GET /api/desktops` includes `os`.
- `GET /api/status` adds `templates`. It keeps `template` (the Debian template's state) for
  compatibility.

### cua-server

- Creating a VM:
  - with `os` missing or `"linux"`, it creates `debian`
  - with a catalog name, it creates that entry
  - with anything else, it is rejected as today
- VMs still report `os: "linux"`, which is cua's OS family.

### Docs

The README and the adf-desktops skill describe the entries, and say where Chrome saves downloads.

## The catalog

A new type in `internal/image`:

```go
// OS is one desktop environment adf can create.
type OS struct {
	Name         string // used in --os, labels and asset names: "debian", "ubuntu"
	Summary      string // one line for adf os and tool descriptions
	Base         string // OCI image the template is built from when no prebuilt image is available
	Version      string // image version; bump when this entry's scripts change
	Setup        string // installs the desktop; runs in the Dockerfile, or when building from Base
	Finish       string // optional; runs on the user's computer after Setup, for parts that cannot be redistributed
	Start        string // installed in the guest as /usr/local/bin/desktop-start
	ResetBrowser string // stops the browser and deletes its profile
	WindowClass  string // X window class of the browser, for the readiness check
}

var Catalog = []OS{debian, ubuntu}

const Default = "debian"

func Lookup(name string) (OS, bool)
```

`Display`, `Width` and `Height` stay shared constants.

Files:

- `internal/image/debian/`: today's `Dockerfile`, `desktop-setup.sh` and `desktop-start.sh`, moved
  with their contents unchanged.
- `internal/image/ubuntu/`: `Dockerfile`, `desktop-setup.sh`, `desktop-finish.sh` and
  `desktop-start.sh`.

| Name | Summary | Base | Version | Window class |
|---|---|---|---|---|
| debian | Debian 13 with openbox and Firefox ESR | debian:trixie-slim | 4 | firefox |
| ubuntu | Ubuntu 26.04 with Xfce and Google Chrome | ubuntu:26.04 | 1 | google-chrome |

## Names and labels

- **Template machines:**
  - Debian keeps `adf-template`; every other entry uses `adf-template-NAME`, such as
    `adf-template-ubuntu`.
  - Every template has `adf.role=template` and `adf.os=NAME`.
- **Desktop labels:**
  - Desktops get `adf.os=NAME` when they are branched.
  - A desktop with no `adf.os` label counts as `debian`. This covers every desktop created before
    this change.
- **Reserved names:** `ValidateName` (any existing desktop) refuses only the exact name
  `template`, so desktops made earlier stay usable. `ValidateNewName` (used by creates) also
  refuses names starting with `template-`. Otherwise a desktop called `template-ubuntu` would map
  to the Ubuntu template's machine name.
- **Desktop type:** `fleet.Desktop` gains an `OS` field.

## Inside the Ubuntu image

### Setup

Setup holds only parts that may be redistributed, and goes into the published image.

- **Base and packages:**
  - Base `ubuntu:26.04`.
  - apt packages: `xvfb`, `xfwm4`, `xfce4-panel`, `xdotool`, `scrot`, `dbus-x11`,
    `x11-xserver-utils` (for `xhost`), `ca-certificates`, `procps`, `curl` and `gpg`.
  - The same fonts as Debian: `fonts-dejavu-core`, `fonts-noto-core`, `fonts-wqy-microhei` and
    `fonts-noto-color-emoji`.
- **User:** a normal user `adf`, with home `/home/adf`.
- **Panel:** a preseeded Xfce panel configuration, so the panel never asks "default config or one
  empty panel" on its first start.
- **Marker:** writes `ubuntu` to `/etc/adf-os`.

### Finish

Finish runs on the user's computer while the template is built. Chrome's terms do not allow
redistributing it, so the published image never contains Chrome.

- Adds Google's signing key and apt repository, then installs `google-chrome-stable`. Builds exist
  for amd64 and arm64.
- Downloads the signing key to a file before converting it, so a failed download never replaces
  a good keyring on a retry.
- Writes managed policies to `/etc/opt/chrome/policies/managed/adf.json`. They turn off:
  - sign-in and sync prompts
  - the default-browser check
  - promotional tabs and the Privacy Sandbox prompt
  - the password manager and autofill
  - metrics reporting and background mode

  They also set a blank start page and a blank new tab page, and set Google as the search engine,
  so users in Europe do not get Chrome's search engine choice dialog.

### desktop-start

The script is idempotent, like today's.

- Starts Xvfb on `:1` at 1280x800 as root, as today.
- Grants the `adf` user the display (`xhost +SI:localuser:adf`). Xvfb runs without `-auth`, so
  this changes nothing today; it keeps working if Xvfb ever gets `-auth`, and fails the script
  early if X is not up.
- Starts, as `adf` and under one D-Bus session, xfwm4, xfce4-panel, and Chrome with these flags:
  `--no-first-run --no-default-browser-check --password-store=basic --hide-crash-restore-bubble
  --start-maximized about:blank`. `--password-store=basic` stops a keyring password dialog from
  appearing.
- Chrome keeps its sandbox: there is no `--no-sandbox`, so there is no warning bar in screenshots.
- Before starting Chrome, the script:
  - removes Chrome's singleton lock. A desktop branched from the template has another hostname,
    and Chrome exits rather than use a lock taken on "another computer";
  - marks the profile as cleanly exited, so no "restore pages" bubble shows. smolvm stops do not
    shut Chrome down gracefully.
- Gives Chrome's window the keyboard once it shows. Chrome can map before xfwm4 manages it, and
  then nothing has focus, so typed keys would go nowhere.

### What agents see

xdotool and scrot still run as root through `smolvm machine exec`, so `internal/computer` does not
change. Chrome saves downloads to `/home/adf/Downloads`. The skill says so, and `list_desktops`
reports each desktop's `os` so agents know which browser they have.

## Templates and memory

### Provisioning

Each entry's template is built the first time that entry is used, from any of: `adf create`,
`adf init --os`, the console, MCP or cua-server. In MCP, cua-server and the console, the "ensure the
template once per process" guard becomes once per entry.

The steps for an entry are:

1. If `/etc/adf-image-version` equals the entry's `Version`, stop here.
2. If `/etc/adf-base-version` differs from `Version`, run `Setup`, then write
   `/etc/adf-base-version`. Prebuilt images skip this step.
3. Run `Finish` if the entry has one.
4. Install the start script, reset the browser profile, and write `/etc/adf-image-version`.

This keeps Debian working as before:

- The Debian v4 prebuilt image already has `/etc/adf-image-version` set to 4, so step 1 ends
  provisioning.
- The Ubuntu Dockerfile writes `/etc/adf-base-version` and `/etc/adf-os`, but not
  `/etc/adf-image-version`, because Chrome is still missing.
- If Finish fails (no network, or Google's repository is down), the next attempt goes straight to
  Finish.

Template machines keep today's size: 2 CPUs, 2048 MiB of elastic memory, an 8 GiB overlay and
network access.

### Idle templates

The Debian template stays running, as today. Other templates stop after `ADF_IDLE_PAUSE` (default
10 minutes) without use.

- **Last use:** every time `WarmTemplate` uses a template other than Debian, it labels it
  `adf.used=<unix seconds>`. Debian creates skip this, so they stay as fast as today.
- **Who stops it:** the idle loop that already pauses idle desktops runs in `adf mcp`, `adf console`
  and `adf cua-server`. It also stops each running template other than Debian whose `adf.used` is
  older than the idle period or missing. It reads the label again just before stopping.
- **Desktops keep running:** desktops branched from a template keep running after it stops. This
  was verified on smolvm 1.41.4 on macOS.
- **Cost of a stop:** the next create from a stopped template restarts it, taking about 5 to 8 s
  instead of about 1 s.
- **Turning it off:** this uses stop rather than pause, so it also works where pausing is
  unavailable. `ADF_IDLE_PAUSE=0` turns it off, as it does for desktops.

### Memory

- **Template start:** when a create has to start a template, the memory check requires room for two
  desktop budgets, one for the template and one for the desktop.
- **Running cap:** `ADF_MAX_DESKTOPS` still counts desktops only.
- **One budget:** all entries share the per-desktop budget (512 MiB, `DesktopBytes`). The README
  records the measured idle memory of an Ubuntu desktop.

## Save and restore keep the OS

smolvm checkpoints do not carry labels: a restored machine has only the labels given at restore.
Restore therefore works as follows:

1. Create the machine from the checkpoint with `adf.role=desktop`, and start it, as today.
2. Read `/etc/adf-os` from the guest.
   - If the file is missing, the OS is `debian`. This covers Debian desktops and every checkpoint
     made before this change.
   - If the name is not in this adf's catalog, restore fails with "this checkpoint holds a NAME
     desktop, which this version of adf does not know; upgrade adf". The machine it created is
     deleted.
3. Set `adf.os` with a new `Runtime` method, `SetLabels(ctx, name, labels)`. It runs
   `smolvm machine update --name NAME --label KEY=VALUE`, which works on a running machine.
4. Wait for that entry's browser window.

`adf save` does not change.

## Waking and readiness

- `waitDesktopReady` takes the window class to look for.
- Waking a stopped desktop runs `desktop-start`, then waits for the window class of the desktop's
  OS, read from its label.
- Resuming a paused desktop waits for the same class.

## Prebuilt images and CI

- **Release names:**

  | Entry | Asset | Release tag |
  |---|---|---|
  | debian | `adf-desktop-v{N}-linux-{arch}.tar.gz` (unchanged, so adf 0.1.x keeps downloading image-v4) | `image-v{N}` |
  | others | `adf-desktop-{os}-v{N}-linux-{arch}.tar.gz` | `image-{os}-v{N}` |

- **Code:** `prebuilt.Name` and `prebuilt.URL` take the entry name.
- **Overrides:**
  - `ADF_IMAGE` keeps its meaning (`build`, a URL, or a local file) and applies to Debian.
  - `ADF_IMAGE_<NAME>`, such as `ADF_IMAGE_UBUNTU`, takes the same values for other entries.
- **Fallback:** if the download fails, the template is built from `Base`, as today.
- **CI (`image.yml`):**
  - Triggers on `image-v*` and `image-*-v*`, and works out the entry from the tag.
  - Builds `internal/image/<os>` for amd64 and arm64.
  - Writes release notes for that entry.

## Compatibility

- Existing desktops and the existing `adf-template` do not change, and count as Debian.
- **Older adf processes:** an older adf that is still running (for example an `adf mcp` started
  before the upgrade):
  - lists Ubuntu desktops and can drive them
  - when it wakes a stopped Ubuntu desktop, looks for a Firefox window and times out after 60 s
  - does not list `adf-template-ubuntu`, because its role is `template`

  The README tells users to restart adf processes after upgrading.
- **Version:** this ships as adf v0.2.0, a new feature.

## Error handling

- **Unknown OS:** refused everywhere with the list of valid names:
  - CLI: an error
  - MCP: enum validation
  - console and cua-server: HTTP 400
- **Failed build step:** a failed Setup or Finish reports the step and its output, as provisioning
  errors do today.
- **No room:** when the memory check refuses a template start, the usual `ErrNoCapacity` message
  says that the template needs room too.

## Testing

### Unit tests (fake runtime)

- **Catalog:**
  - `Lookup` and `Default` work.
  - Every entry has scripts, a version and a window class.
  - Every name is valid in labels and asset names.
- **Create:**
  - `--os ubuntu` builds `adf-template-ubuntu` from the Ubuntu prebuilt image, branches from it,
    and labels the desktop `adf.os=ubuntu`.
  - A create without `--os` branches from `adf-template` and labels the desktop `adf.os=debian`.
- **List:** an unlabeled desktop reports `debian`.
- **Provisioning steps:**
  - An image with `/etc/adf-image-version` set runs nothing.
  - An image with only `/etc/adf-base-version` runs Finish and the final steps.
  - An image with neither runs Setup and Finish.
  - A retry after a failed Finish skips Setup.
- **Names:** `ValidateNewName` refuses `template-x` for creates; `ValidateName` refuses only `template`.
- **Restore:**
  - It reads `/etc/adf-os` and sets the label.
  - A missing file means `debian`.
  - An unknown name gives an error and deletes the machine.
- **Readiness:** waking and resuming wait for the entry's window class.
- **Idle templates:**
  - A template other than Debian that is past the idle period is stopped.
  - The Debian template is kept.
  - A recently used template is kept.
  - An idle period of 0 does nothing.
- **Capacity:** a create that must start a template needs room for two budgets.
- **MCP:**
  - The `os` enum is in the schema, with `debian` as the default, and unknown values are rejected.
  - `list_desktops` reports `os`.
  - `fleet_status` reports templates.
- **Console:**
  - Create accepts `os`.
  - The desktop list includes `os`.
  - The status includes templates.
- **cua-server:** `linux` creates Debian, `ubuntu` creates Ubuntu, and `windows` is rejected.
- **Prebuilt:** names and URLs are right for both entries, and `ADF_IMAGE_UBUNTU` is honoured.

### Integration tests (real smolvm, `-tags integration`)

- **Ubuntu desktop:**
  - The Chrome window is visible.
  - Typed text into the address bar shows up in a screenshot.
  - During development, a person checks the screenshot for warning bars and first-run bars.
- **Pause and save:**
  - Pause and resume an Ubuntu desktop.
  - Save, delete and restore it: the restored desktop keeps `adf.os=ubuntu` and Chrome.
- **Mixed fleet:** Debian and Ubuntu desktops run at the same time.
- **Idle template:** an idle Ubuntu template stops, then a new create starts it again.

### Measurements

The README records:

- the idle host memory of an Ubuntu desktop
- the time of the first Ubuntu template build (prebuilt download plus Chrome)
- the create time

## Risks checked first

These are the plan's first tasks, because each one can change the design.

1. **Chrome's sandbox:** check that it works as a normal user inside the libkrun guest kernel,
   through user namespaces or the setuid helper. If neither works, stop and ask the user. The
   choices would be `--no-sandbox` with its warning bar, or a different browser build.
2. **Chrome on arm64:** check that the arm64 `google-chrome-stable` package installs on
   `ubuntu:26.04` arm64 with all its dependencies.
3. **Xfce under Xvfb:** check that xfwm4 and xfce4-panel start under Xvfb with no first-run dialog.

## Rollout

1. One PR: the catalog, the Ubuntu scripts and Dockerfile, the CI changes, and the CLI, MCP,
   console and cua-server changes, with tests and README updates.
2. After it merges, push the tag `image-ubuntu-v1` and wait for the image workflow to publish the
   assets.
3. Release adf v0.2.0. Until step 2 finishes, adf builds the Ubuntu template from `ubuntu:26.04`
   instead of downloading it.

## Later

- More Linux entries, such as Fedora, or Debian with Chrome.
- Hosted Linux variants.
- Android, Windows and macOS, as their own sub-projects with their own specs.
