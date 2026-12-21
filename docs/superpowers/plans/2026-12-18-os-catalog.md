# OS Catalog (Ubuntu Desktops) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Let every adf desktop be created from a catalog of desktop environments: Debian with Firefox (the default, unchanged) or Ubuntu 26.04 with Xfce and Google Chrome.

**Architecture:** `internal/image` gains a catalog (`image.OS` entries with their scripts). The fleet keeps one template machine per entry (`adf-template` for Debian, `adf-template-ubuntu` for Ubuntu) and labels templates and desktops with `adf.os`. Chrome is installed on the user's computer by a per-entry "finish" script, never in the published image. Restores read `/etc/adf-os` from the guest, because smolvm checkpoints drop labels. Templates other than Debian stop when idle. The CLI, MCP server, console and cua-server take an optional OS.

**Tech Stack:** Go 1.25, cobra, modelcontextprotocol/go-sdk v1.8.0, google/jsonschema-go, smolvm 1.41 CLI, POSIX sh guest scripts, GitHub Actions with docker buildx, vanilla JS console.

**Spec:** `docs/superpowers/specs/2026-12-18-os-catalog-design.md`

## Ground rules

- Work on branch `os-catalog` in `~/Desktop/personal/sandbox` (it already exists and holds the spec commit). Run every command from the repo root.
- Never write an em dash anywhere (code, comments, docs, commit messages). Use commas, colons or parentheses.
- End every commit message with a blank line and `Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>`.
- Do not commit the untracked `.claude/` directory. Stage files by name, never with `git add -A` or `git add .`.
- smolvm 1.41.4 is installed on this Mac (Apple silicon, arm64). Unit tests use the in-memory fake runtime, `internal/fleet/fleettest`.
- Do not push, open a PR or push tags until the user says so (Task 16).

## File map

| File | Responsibility |
|---|---|
| `internal/image/image.go` | Catalog: `OS` type, `Debian`, `Ubuntu`, `Catalog`, `Default`, `Lookup`, `Names`; display constants |
| `internal/image/debian/*` | Debian scripts and Dockerfile (moved from `internal/image/`, contents unchanged) |
| `internal/image/ubuntu/*` | Ubuntu setup, finish and start scripts, Dockerfile (new) |
| `internal/image/image_test.go` | Catalog and script checks |
| `.github/workflows/image.yml` | Builds the image named by the tag (`image-vN` or `image-ubuntu-vN`) |
| `internal/prebuilt/prebuilt.go` | Asset names, tags and URLs per entry |
| `internal/smolvm/client.go` | New `SetLabels` |
| `internal/fleet/fleet.go` | Desktops, capacity, restore; Runtime interface; Manager fields |
| `internal/fleet/template.go` (new) | Everything about templates: names, locks, provisioning, warming, readiness, status, idle stop |
| `internal/fleet/fleettest/fake.go` | Fake `SetLabels` |
| `cmd/adf/prebuilt.go` | Per-entry image source and `ADF_IMAGE_<NAME>` |
| `cmd/adf/lifecycle.go` | `--os` on `init` and `create`, OS column in `ls`, templates in `status`, new `os` command |
| `cmd/adf/limits.go`, `mcp.go`, `cua.go` | Idle loop also stops idle templates, even without an activity log |
| `cmd/adf/save.go` | `restore` prints the OS |
| `internal/mcpserver/*` | `os` on `create_desktop` (enum), `os` in `list_desktops`, instructions |
| `internal/console/console.go`, `web/*` | `os` in the API, OS picker, OS badge |
| `internal/cuaserver/vms.go`, `server.go` | Map Cua `os` to a catalog entry |
| `README.md`, `skills/adf-desktops/SKILL.md`, `plugin/skills/adf-desktops/SKILL.md` | Docs |
| `tests/integration/ubuntu_test.go` (new) | End-to-end Ubuntu checks on real smolvm |

---

### Task 1: Ubuntu scripts, checked by hand in a VM

This task answers the spec's three risks before any Go changes: Chrome's sandbox as a normal user in the libkrun guest, Chrome's arm64 package on Ubuntu 26.04, and Xfce under Xvfb with no first-run dialog. **If Chrome cannot run with its sandbox (Step 8), stop and ask the user** whether to accept `--no-sandbox` (with its warning bar) or use another browser build.

**Files:**
- Create: `internal/image/ubuntu/desktop-setup.sh`
- Create: `internal/image/ubuntu/desktop-finish.sh`
- Create: `internal/image/ubuntu/desktop-start.sh`
- Create: `internal/image/ubuntu/Dockerfile`

- [ ] **Step 1: Write `internal/image/ubuntu/desktop-setup.sh`**

```sh
#!/bin/sh
# Provision the Ubuntu agent desktop. Runs once per template: in the image build, or on the
# user's computer when adf builds the template from ubuntu:26.04.
# Stack: Xvfb (virtual X display), xfwm4 (window manager), xfce4-panel (taskbar), xdotool
# (input), scrot (screenshots) and the same fonts as the Debian desktop. Google Chrome is not
# installed here: desktop-finish.sh installs it on the user's computer, because Chrome may not
# be redistributed in a published image. curl and gpg are for that step.
set -eu

export DEBIAN_FRONTEND=noninteractive
apt-get update -qq
apt-get install -y -qq --no-install-recommends \
  xvfb xfwm4 xfce4-panel xdotool scrot \
  dbus-x11 x11-xserver-utils ca-certificates procps curl gpg \
  fonts-dejavu-core fonts-noto-core fonts-wqy-microhei fonts-noto-color-emoji \
  >/dev/null
apt-get clean
rm -rf /var/lib/apt/lists/*

# Chrome runs as this normal user, so its sandbox works without --no-sandbox (which would put
# a warning bar in every screenshot).
id adf >/dev/null 2>&1 || useradd --create-home --shell /bin/bash adf

# One top panel with the window list and a clock. Writing the panel's settings up front also
# stops it from asking "default config or one empty panel" on its first start.
conf=/home/adf/.config/xfce4/xfconf/xfce-perchannel-xml
mkdir -p "$conf"
cat > "$conf/xfce4-panel.xml" <<'EOF'
<?xml version="1.0" encoding="UTF-8"?>
<channel name="xfce4-panel" version="1.0">
  <property name="configver" type="int" value="2"/>
  <property name="panels" type="array">
    <value type="int" value="1"/>
    <property name="panel-1" type="empty">
      <property name="position" type="string" value="p=6;x=0;y=0"/>
      <property name="length" type="uint" value="100"/>
      <property name="position-locked" type="bool" value="true"/>
      <property name="size" type="uint" value="30"/>
      <property name="plugin-ids" type="array">
        <value type="int" value="1"/>
        <value type="int" value="2"/>
        <value type="int" value="3"/>
      </property>
    </property>
  </property>
  <property name="plugins" type="empty">
    <property name="plugin-1" type="string" value="tasklist"/>
    <property name="plugin-2" type="string" value="separator">
      <property name="expand" type="bool" value="true"/>
      <property name="style" type="uint" value="0"/>
    </property>
    <property name="plugin-3" type="string" value="clock"/>
  </property>
</channel>
EOF
chown -R adf:adf /home/adf/.config

# Which catalog entry this is. adf reads it after restoring a saved copy, because smolvm
# checkpoints do not keep labels.
echo ubuntu > /etc/adf-os
echo "desktop packages installed"
```

- [ ] **Step 2: Write `internal/image/ubuntu/desktop-finish.sh`**

```sh
#!/bin/sh
# Install Google Chrome on the Ubuntu desktop. adf runs this on the user's computer while it
# builds the template, never in the published image: Chrome's terms do not allow
# redistributing it. Safe to run again after a failure.
set -eu

export DEBIAN_FRONTEND=noninteractive
install -d -m 755 /etc/apt/keyrings
# Download to a temp file first, so a failed or cut-off download never overwrites a good keyring.
key="$(mktemp)"
curl -fsSL -o "$key" https://dl.google.com/linux/linux_signing_key.pub
gpg --dearmor --yes -o /etc/apt/keyrings/google-chrome.gpg "$key"
rm -f "$key"
arch="$(dpkg --print-architecture)"
echo "deb [arch=${arch} signed-by=/etc/apt/keyrings/google-chrome.gpg] https://dl.google.com/linux/chrome/deb/ stable main" \
  > /etc/apt/sources.list.d/google-chrome.list
apt-get update -qq
apt-get install -y -qq --no-install-recommends google-chrome-stable >/dev/null
apt-get clean
rm -rf /var/lib/apt/lists/*

# Policies that cover the sign-in, sync, default-browser, promotion, Privacy Sandbox, password,
# autofill and search engine choice prompts, and set a blank start page, matching the Debian
# desktop's Firefox policies. (The first-run dialog is handled by the --no-first-run flag in
# desktop-start.sh.)
mkdir -p /etc/opt/chrome/policies/managed
cat > /etc/opt/chrome/policies/managed/adf.json <<'EOF'
{
  "BrowserSignin": 0,
  "SyncDisabled": true,
  "DefaultBrowserSettingEnabled": false,
  "PromotionalTabsEnabled": false,
  "PrivacySandboxPromptEnabled": false,
  "PasswordManagerEnabled": false,
  "AutofillAddressEnabled": false,
  "AutofillCreditCardEnabled": false,
  "MetricsReportingEnabled": false,
  "BackgroundModeEnabled": false,
  "BookmarkBarEnabled": false,
  "ShowHomeButton": false,
  "HomepageIsNewTabPage": false,
  "NewTabPageLocation": "about:blank",
  "RestoreOnStartup": 4,
  "RestoreOnStartupURLs": ["about:blank"],
  "DefaultSearchProviderEnabled": true,
  "DefaultSearchProviderName": "Google",
  "DefaultSearchProviderSearchURL": "https://www.google.com/search?q={searchTerms}"
}
EOF
echo "Google Chrome installed"
```

- [ ] **Step 3: Write `internal/image/ubuntu/desktop-start.sh`**

```sh
#!/bin/sh
# Start the Ubuntu agent desktop. Idempotent: a second run starts only what is missing.
# Xvfb runs as root, as on the Debian desktop, so xdotool and scrot (run as root through smolvm
# exec) reach it. The session (xfwm4, xfce4-panel, Chrome) runs as the user adf, so Chrome
# keeps its sandbox and shows no --no-sandbox warning bar.
# Usage: desktop-start [WIDTHxHEIGHT]
set -eu

GEOMETRY="${1:-1280x800}"
export DISPLAY=:1

if ! pgrep -x Xvfb >/dev/null; then
  nohup Xvfb :1 -screen 0 "${GEOMETRY}x24" -nolisten tcp >/tmp/xvfb.log 2>&1 &
fi
i=0
until [ -S /tmp/.X11-unix/X1 ] || [ "$i" -ge 100 ]; do i=$((i + 1)); sleep 0.05; done
# Insurance in case Xvfb ever gets -auth (today it accepts every local client, so this changes
# nothing). It also stops the script early if X did not come up.
xhost +SI:localuser:adf >/dev/null

# One D-Bus session for the whole desktop; xfwm4 and the panel read their settings through it.
if ! pgrep -x -u adf dbus-daemon >/dev/null; then
  runuser -u adf -- dbus-launch > /tmp/adf-dbus.env
fi
as_adf() {
  # shellcheck disable=SC2046
  runuser -u adf -- env HOME=/home/adf USER=adf LOGNAME=adf DISPLAY=:1 \
    $(grep '^DBUS_SESSION_BUS_ADDRESS=' /tmp/adf-dbus.env) "$@"
}

pgrep -x xfwm4 >/dev/null || as_adf nohup xfwm4 --compositor=off >/tmp/xfwm4.log 2>&1 &
pgrep -x xfce4-panel >/dev/null || as_adf nohup xfce4-panel >/tmp/xfce4-panel.log 2>&1 &
if ! pgrep -x chrome >/dev/null; then
  profile=/home/adf/.config/google-chrome
  # Chrome is not running, so its singleton lock is stale. A desktop branched from the template
  # has another hostname, and Chrome refuses a lock taken on "another computer".
  rm -f "$profile/SingletonLock" "$profile/SingletonSocket" "$profile/SingletonCookie"
  # After any stop (smolvm stops do not shut Chrome down gracefully), mark the profile as
  # cleanly exited, so Chrome does not offer to restore pages.
  prefs="$profile/Default/Preferences"
  if [ -f "$prefs" ]; then
    runuser -u adf -- sed -i 's/"exit_type":"Crashed"/"exit_type":"Normal"/; s/"exited_cleanly":false/"exited_cleanly":true/' "$prefs"
  fi
  as_adf nohup google-chrome-stable --no-first-run --no-default-browser-check --password-store=basic \
    --hide-crash-restore-bubble --start-maximized about:blank >/tmp/chrome.log 2>&1 &
  # Give Chrome the keyboard once its window shows. It can map before xfwm4 manages it, and
  # then nothing has focus, so typed keys would go nowhere. Retry until the focus sticks.
  (
    i=0
    while [ "$i" -lt 100 ]; do
      w="$(xdotool search --onlyvisible --class google-chrome 2>/dev/null | head -n 1)"
      if [ -n "$w" ]; then
        xdotool windowactivate "$w" || true
        [ "$(xdotool getactivewindow 2>/dev/null)" = "$w" ] && break
      fi
      i=$((i + 1))
      sleep 0.1
    done
  ) >/dev/null 2>&1 &
fi

echo "desktop started on DISPLAY=:1 (${GEOMETRY})"
```

- [ ] **Step 4: Write `internal/image/ubuntu/Dockerfile`**

```dockerfile
# The adf Ubuntu desktop image: Ubuntu 26.04 with Xvfb, xfwm4, xfce4-panel, xdotool, scrot and
# fonts, provisioned by the same script adf uses when it builds the template locally.
# Google Chrome is not in this image: adf installs it on the user's computer
# (desktop-finish.sh), because Chrome may not be redistributed. So the image records
# /etc/adf-base-version, and adf writes /etc/adf-image-version once Chrome is in.
FROM ubuntu:26.04
COPY desktop-setup.sh /tmp/adf-setup.sh
RUN sh /tmp/adf-setup.sh && rm /tmp/adf-setup.sh
ARG ADF_IMAGE_VERSION
RUN test -n "$ADF_IMAGE_VERSION" && echo "$ADF_IMAGE_VERSION" > /etc/adf-base-version
```

- [ ] **Step 5: Create a scratch VM and run setup**

```sh
M=adf-spike-ubuntu
SCRATCH=$(mktemp -d)
smolvm machine delete --name $M --force 2>/dev/null
smolvm machine create --name $M --image ubuntu:26.04 --cpus 2 --mem 2048 --overlay 8 --net
smolvm machine start --name $M
put() { smolvm machine exec --name $M -i -- sh -c "cat > $2" < "$1"; }
put internal/image/ubuntu/desktop-setup.sh /tmp/adf-setup.sh
time smolvm machine exec --name $M -- sh /tmp/adf-setup.sh
```

Expected: ends with `desktop packages installed`. If apt cannot find a package, fix the name in the script (for example, `dbus-x11` may need `dbus` next to it) and rerun.

- [ ] **Step 6: Run finish twice**

```sh
put internal/image/ubuntu/desktop-finish.sh /tmp/adf-finish.sh
time smolvm machine exec --name $M -- sh /tmp/adf-finish.sh
smolvm machine exec --name $M -- sh /tmp/adf-finish.sh
smolvm machine exec --name $M -- google-chrome-stable --version
```

Expected: both runs end with `Google Chrome installed` (the second proves a retry works), and the version prints (Google Chrome 159 or later, arm64 build). This answers risk 2. If the second run fails with an apt "Conflicting values set for option Signed-By" error, change the finish script to write its source list only when `/etc/apt/sources.list.d/google-chrome.list` does not exist yet, then repeat this step.

- [ ] **Step 7: Start the desktop and look at it**

```sh
put internal/image/ubuntu/desktop-start.sh /usr/local/bin/desktop-start
smolvm machine exec --name $M -- chmod 755 /usr/local/bin/desktop-start
smolvm machine exec --name $M -- desktop-start
sleep 5
smolvm machine exec --name $M -- desktop-start   # idempotent: starts nothing new
smolvm machine exec --name $M -- env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome
smolvm machine exec --name $M -- sh -c 'pgrep -x xfwm4 | wc -l; pgrep -x xfce4-panel | wc -l; pgrep -x Xvfb | wc -l'
shot() { smolvm machine exec --name $M -- sh -c 'DISPLAY=:1 scrot -o /tmp/s.png && base64 -w0 /tmp/s.png' | base64 -d > "$1"; }
shot $SCRATCH/ubuntu-start.png
echo $SCRATCH/ubuntu-start.png
```

Expected: `xdotool search` prints at least one window id; each `pgrep` count is `1`. Open the PNG (Read tool). It must show a maximized Chrome on a blank page, a top panel with a window button and a clock, and nothing else: no panel welcome dialog, no keyring dialog, no "unsupported command-line flag" or sandbox warning bar, no sign-in, first-run or default-browser bubble. This answers risk 3. If something shows, read `/tmp/xfce4-panel.log`, `/tmp/xfwm4.log` or `/tmp/chrome.log` in the guest, fix the script, `put` it again, restart the session (`smolvm machine stop --name $M && smolvm machine start --name $M`, then `desktop-start`) and repeat.

- [ ] **Step 8: Check Chrome's sandbox**

```sh
smolvm machine exec --name $M -- ps -o user=,comm= -C chrome | sort | uniq -c
smolvm machine exec --name $M -- env DISPLAY=:1 xdotool key --clearmodifiers ctrl+l
smolvm machine exec --name $M -- env DISPLAY=:1 xdotool type --delay 20 chrome://sandbox
smolvm machine exec --name $M -- env DISPLAY=:1 xdotool key Return
sleep 2
shot $SCRATCH/ubuntu-sandbox.png
```

Expected: every `chrome` process belongs to `adf`, and the screenshot of `chrome://sandbox` says "You are adequately sandboxed." with Layer 1 "Namespace Sandbox" or "SUID Sandbox". This answers risk 1. **If it is not adequately sandboxed, or Chrome refuses to start (see `/tmp/chrome.log`), stop here and ask the user how to proceed.**

- [ ] **Step 9: Check a forced stop leaves no restore bubble**

```sh
smolvm machine stop --name $M --force
smolvm machine start --name $M
smolvm machine exec --name $M -- desktop-start
sleep 5
shot $SCRATCH/ubuntu-after-crash.png
```

Expected: the screenshot shows Chrome on a blank page with no "Restore pages?" bubble.

- [ ] **Step 10: Measure memory, then remove the VM**

```sh
pid=$(smolvm machine ls --json | python3 -c 'import json,sys; print([m["pid"] for m in json.load(sys.stdin) if m["name"]=="adf-spike-ubuntu"][0])')
ps -o rss= -p "$pid"
smolvm machine exec --name $M -- free -m
smolvm machine delete --name $M --force
```

Note the RSS (KB) and guest `free -m` output for the final report. The VM is deleted afterwards.

- [ ] **Step 11: Commit**

```sh
git add internal/image/ubuntu/desktop-setup.sh internal/image/ubuntu/desktop-finish.sh internal/image/ubuntu/desktop-start.sh internal/image/ubuntu/Dockerfile
git commit -m "Add the Ubuntu desktop scripts

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 2: The image catalog

**Files:**
- Move: `internal/image/Dockerfile`, `internal/image/desktop-setup.sh`, `internal/image/desktop-start.sh` to `internal/image/debian/`
- Modify: `internal/image/image.go` (full rewrite)
- Modify: `internal/image/image_test.go` (full rewrite)
- Modify (mechanical renames): `internal/fleet/fleet.go`, `internal/fleet/fleet_test.go`, `internal/console/console_test.go`, `internal/mcpserver/server_test.go`, `internal/cuaserver/server_test.go`, `cmd/adf/prebuilt.go`

- [ ] **Step 1: Move the Debian files**

```sh
mkdir -p internal/image/debian
git mv internal/image/Dockerfile internal/image/debian/Dockerfile
git mv internal/image/desktop-setup.sh internal/image/debian/desktop-setup.sh
git mv internal/image/desktop-start.sh internal/image/debian/desktop-start.sh
```

- [ ] **Step 2: Write the failing tests: replace `internal/image/image_test.go`**

```go
package image

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestCatalog(t *testing.T) {
	if len(Catalog) == 0 || Catalog[0].Name != Default {
		t.Fatalf("the catalog must start with the default entry %q", Default)
	}
	// Names go into labels, release tags (image-NAME-vN) and ADF_IMAGE_NAME, so no dashes.
	valid := regexp.MustCompile(`^[a-z][a-z0-9]*$`)
	geometry := fmt.Sprintf(`GEOMETRY="${1:-%dx%d}"`, Width, Height)
	seen := map[string]bool{}
	for _, o := range Catalog {
		if !valid.MatchString(o.Name) || seen[o.Name] {
			t.Errorf("bad or repeated name %q", o.Name)
		}
		seen[o.Name] = true
		if o.Summary == "" || o.Base == "" || o.Version == "" || o.Setup == "" || o.Start == "" ||
			o.ResetBrowser == "" || o.WindowClass == "" {
			t.Errorf("%s: every field but Finish must be set", o.Name)
		}
		if !strings.Contains(o.Start, "Xvfb "+Display+" ") || !strings.Contains(o.Start, geometry) {
			t.Errorf("%s: the start script must run Xvfb on %s with the default geometry %dx%d", o.Name, Display, Width, Height)
		}
		if strings.Contains(commands(o.Start), "pgrep -f") {
			t.Errorf("%s: the start script must match processes by name (pgrep -x), not by command line", o.Name)
		}
		if strings.Contains(commands(o.ResetBrowser), "pkill -f") {
			t.Errorf("%s: the browser reset must not use pkill -f, which can match its own shell", o.Name)
		}
		if got, ok := Lookup(o.Name); !ok || got.Name != o.Name {
			t.Errorf("Lookup(%q) = %q, %v", o.Name, got.Name, ok)
		}
	}
	if got, ok := Lookup(""); !ok || got.Name != Default {
		t.Errorf("Lookup(\"\") = %q, %v; want the default", got.Name, ok)
	}
	if _, ok := Lookup("windows"); ok {
		t.Error("Lookup(\"windows\") should fail")
	}
	if got := strings.Join(Names(), ","); got != "debian,ubuntu" {
		t.Errorf("Names() = %q", got)
	}
}

// commands returns script without its comment lines, so checks for flags and commands do not
// match the prose that explains them.
func commands(script string) string {
	var out []string
	for _, line := range strings.Split(script, "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out = append(out, line)
		}
	}
	return strings.Join(out, "\n")
}

// heredoc returns the body of the heredoc that starts right after marker.
func heredoc(t *testing.T, script, marker string) string {
	t.Helper()
	i := strings.Index(script, marker+"\n")
	if i < 0 {
		t.Fatalf("no heredoc after %q", marker)
	}
	body := script[i+len(marker)+1:]
	j := strings.Index(body, "\nEOF\n")
	if j < 0 {
		t.Fatalf("the heredoc after %q is not closed", marker)
	}
	return body[:j]
}

func TestDebianDesktop(t *testing.T) {
	for _, pkg := range []string{"xvfb", "openbox", "xdotool", "scrot", "firefox-esr",
		"fonts-noto-core", "fonts-wqy-microhei", "fonts-noto-color-emoji"} {
		if !strings.Contains(Debian.Setup, pkg) {
			t.Errorf("setup script does not install %s", pkg)
		}
	}
	// Debian's firefox-esr reads policies only from its install directory; files in
	// /etc/firefox-esr/policies or defaults/pref are silently ignored.
	body := heredoc(t, Debian.Setup, "cat > /usr/lib/firefox-esr/distribution/policies.json <<'EOF'")
	var doc struct {
		Policies map[string]json.RawMessage `json:"policies"`
	}
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("policies.json is not valid JSON: %v", err)
	}
	for _, name := range []string{"NewTabPage", "Homepage", "FirefoxHome", "UserMessaging", "DisableTelemetry", "Preferences"} {
		if _, ok := doc.Policies[name]; !ok {
			t.Errorf("policies.json is missing %s", name)
		}
	}
	for _, pref := range []string{"browser.aboutwelcome.enabled", "datareporting.policy.dataSubmissionPolicyBypassNotification",
		"browser.sessionstore.resume_from_crash", "dom.ipc.processPrelaunch.enabled"} {
		if !strings.Contains(string(doc.Policies["Preferences"]), `"`+pref+`"`) {
			t.Errorf("policies.json Preferences is missing %s", pref)
		}
	}
	if !strings.Contains(Debian.ResetBrowser, "/root/.config/mozilla") {
		t.Error("browser reset must remove the XDG profile directory")
	}
}

func TestUbuntuDesktop(t *testing.T) {
	for _, pkg := range []string{"xvfb", "xfwm4", "xfce4-panel", "xdotool", "scrot", "dbus-x11", "x11-xserver-utils",
		"curl", "gpg", "fonts-noto-core", "fonts-wqy-microhei", "fonts-noto-color-emoji"} {
		if !strings.Contains(Ubuntu.Setup, pkg) {
			t.Errorf("setup script does not install %s", pkg)
		}
	}
	if strings.Contains(commands(Ubuntu.Setup), "google-chrome") {
		t.Error("Chrome must not be in the published image; install it in the finish script")
	}
	if !strings.Contains(Ubuntu.Finish, "google-chrome-stable") {
		t.Error("finish script does not install google-chrome-stable")
	}
	if !strings.Contains(Ubuntu.Setup, "echo ubuntu > /etc/adf-os") {
		t.Error("setup script must record its entry in /etc/adf-os, which restore reads")
	}
	panel := heredoc(t, Ubuntu.Setup, `cat > "$conf/xfce4-panel.xml" <<'EOF'`)
	var channel struct {
		XMLName xml.Name `xml:"channel"`
	}
	if err := xml.Unmarshal([]byte(panel), &channel); err != nil {
		t.Errorf("panel settings are not valid XML: %v", err)
	}
	var policies map[string]json.RawMessage
	if err := json.Unmarshal([]byte(heredoc(t, Ubuntu.Finish, "cat > /etc/opt/chrome/policies/managed/adf.json <<'EOF'")), &policies); err != nil {
		t.Fatalf("Chrome policies are not valid JSON: %v", err)
	}
	for _, name := range []string{"BrowserSignin", "SyncDisabled", "DefaultBrowserSettingEnabled", "PromotionalTabsEnabled",
		"PrivacySandboxPromptEnabled", "PasswordManagerEnabled", "MetricsReportingEnabled", "BackgroundModeEnabled",
		"NewTabPageLocation", "RestoreOnStartupURLs"} {
		if _, ok := policies[name]; !ok {
			t.Errorf("Chrome policies are missing %s", name)
		}
	}
	for _, want := range []string{"runuser -u adf", "xhost +SI:localuser:adf", "--password-store=basic", "--no-first-run", "exit_type", "SingletonLock"} {
		if !strings.Contains(Ubuntu.Start, want) {
			t.Errorf("start script is missing %q", want)
		}
	}
	if strings.Contains(commands(Ubuntu.Start), "--no-sandbox") {
		t.Error("Chrome must keep its sandbox: --no-sandbox shows a warning bar in every screenshot")
	}
	if !strings.Contains(Ubuntu.ResetBrowser, "/home/adf/.config/google-chrome") {
		t.Error("browser reset must remove Chrome's profile")
	}
}
```

- [ ] **Step 3: Run the tests to see them fail**

Run: `go test ./internal/image/`
Expected: FAIL to compile (`undefined: Catalog`, `undefined: Debian`, and so on).

- [ ] **Step 4: Replace `internal/image/image.go`**

```go
// Package image holds the desktops adf can create: a catalog with one entry per desktop
// environment (distribution, desktop and browser), its provisioning scripts, and the display
// constants every entry shares.
package image

import _ "embed"

// Display is the X display every desktop runs on.
const Display = ":1"

// Screen size. 1280x800 stays within current computer-use models' screenshot limits.
const (
	Width  = 1280
	Height = 800
)

// OS is one desktop environment adf can create.
type OS struct {
	Name    string // used in --os, the adf.os label, release tags and ADF_IMAGE_<NAME>
	Summary string // one line for adf os and tool descriptions
	Base    string // OCI image the template is built from when no prebuilt image is available
	// Version is written to /etc/adf-image-version once a template is provisioned. Bump it
	// whenever this entry's scripts change, then push the matching image tag.
	Version string
	Setup   string // installs the desktop; runs in the Dockerfile, or when building from Base
	// Finish, when set, runs on the user's computer after Setup, for parts that may not be
	// redistributed in a published image (Google Chrome).
	Finish       string
	Start        string // installed in the guest as /usr/local/bin/desktop-start
	ResetBrowser string // stops the browser and deletes its profile, so the next start opens a fresh one
	WindowClass  string // X window class of the browser; the desktop is ready once it shows a window
}

// Default is the entry used when none is named. Desktops made before the catalog existed
// have no adf.os label and are this entry.
const Default = "debian"

//go:embed debian/desktop-setup.sh
var debianSetup string

//go:embed debian/desktop-start.sh
var debianStart string

//go:embed ubuntu/desktop-setup.sh
var ubuntuSetup string

//go:embed ubuntu/desktop-finish.sh
var ubuntuFinish string

//go:embed ubuntu/desktop-start.sh
var ubuntuStart string

// Debian is the original adf desktop: Debian 13 with openbox, tint2 and Firefox ESR.
var Debian = OS{
	Name:    "debian",
	Summary: "Debian 13 with openbox and Firefox ESR",
	Base:    "debian:trixie-slim",
	Version: "4",
	Setup:   debianSetup,
	Start:   debianStart,
	ResetBrowser: `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 20 ]; do i=$((i + 1)); sleep 0.25; done
rm -rf /root/.mozilla /root/.config/mozilla /root/.cache/mozilla
true`,
	WindowClass: "firefox",
}

// Ubuntu is Ubuntu 26.04 with xfwm4, xfce4-panel and Google Chrome, which runs as the user adf.
var Ubuntu = OS{
	Name:    "ubuntu",
	Summary: "Ubuntu 26.04 with Xfce and Google Chrome",
	Base:    "ubuntu:26.04",
	Version: "1",
	Setup:   ubuntuSetup,
	Finish:  ubuntuFinish,
	Start:   ubuntuStart,
	ResetBrowser: `pkill -x chrome
i=0
while pgrep -x chrome >/dev/null && [ "$i" -lt 20 ]; do i=$((i + 1)); sleep 0.25; done
rm -rf /home/adf/.config/google-chrome /home/adf/.cache/google-chrome
true`,
	WindowClass: "google-chrome",
}

// Catalog lists every entry, the default first.
var Catalog = []OS{Debian, Ubuntu}

// Lookup returns the entry called name; an empty name means Default.
func Lookup(name string) (OS, bool) {
	if name == "" {
		name = Default
	}
	for _, o := range Catalog {
		if o.Name == name {
			return o, true
		}
	}
	return OS{}, false
}

// Names lists the entries' names in catalog order.
func Names() []string {
	out := make([]string, 0, len(Catalog))
	for _, o := range Catalog {
		out = append(out, o.Name)
	}
	return out
}
```

- [ ] **Step 5: Rename the old constants everywhere else**

```sh
perl -pi -e 's/image\.Version\b/image.Debian.Version/g; s/image\.SetupScript\b/image.Debian.Setup/g; s/image\.StartScript\b/image.Debian.Start/g; s/image\.ResetBrowserScript\b/image.Debian.ResetBrowser/g' \
  internal/fleet/fleet.go internal/fleet/fleet_test.go internal/console/console_test.go \
  internal/mcpserver/server_test.go internal/cuaserver/server_test.go cmd/adf/prebuilt.go
grep -rn 'image\.\(Version\|SetupScript\|StartScript\|ResetBrowserScript\)\b' --include=*.go internal cmd tests
```

Expected: the `grep` prints nothing.

- [ ] **Step 6: Run all tests**

Run: `go vet ./... && go test ./...`
Expected: PASS everywhere.

- [ ] **Step 7: Commit**

```sh
git add internal/image internal/fleet/fleet.go internal/fleet/fleet_test.go internal/console/console_test.go \
  internal/mcpserver/server_test.go internal/cuaserver/server_test.go cmd/adf/prebuilt.go
git commit -m "Turn the desktop image into a catalog with Debian and Ubuntu entries

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 3: Build any entry's image in CI

**Files:**
- Modify: `.github/workflows/image.yml` (full rewrite)

- [ ] **Step 1: Replace `.github/workflows/image.yml`**

```yaml
name: Desktop image

# Push a tag to build one catalog entry's desktop image for both architectures and attach it
# to a GitHub Release: image-vN for Debian (N is image.Debian.Version in
# internal/image/image.go), image-ubuntu-vN for Ubuntu (image.Ubuntu.Version), and so on.
on:
  push:
    tags: ["image-v*", "image-*-v*"]

permissions:
  contents: write

jobs:
  build:
    strategy:
      matrix:
        arch: [amd64, arm64]
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v7
      - uses: docker/setup-qemu-action@v4
      - uses: docker/setup-buildx-action@v4
      - name: Build and export
        run: |
          rest="${GITHUB_REF_NAME#image-}"
          version="${rest##*v}"
          case "$rest" in
            v[0-9]*) os=debian; prefix="adf-desktop-v" ;; # image-vN: no OS part (the default entry)
            *) os="${rest%-v*}"; prefix="adf-desktop-${os}-v" ;;
          esac
          test -f "internal/image/${os}/Dockerfile"
          name="${prefix}${version}-linux-${{ matrix.arch }}.tar"
          docker buildx build --platform "linux/${{ matrix.arch }}" \
            --build-arg "ADF_IMAGE_VERSION=${version}" \
            --output "type=docker,dest=${name}" "internal/image/${os}"
          gzip -9 "${name}"
          sha256sum "${name}.gz" > "${name}.gz.sha256"
          ls -la "${name}.gz"
      - uses: actions/upload-artifact@v7
        with:
          name: image-${{ matrix.arch }}
          path: adf-desktop-*

  release:
    needs: build
    runs-on: ubuntu-latest
    steps:
      - uses: actions/download-artifact@v8
        with:
          merge-multiple: true
      - name: Publish release
        env:
          GH_TOKEN: ${{ github.token }}
        run: |
          gh release create "${GITHUB_REF_NAME}" adf-desktop-* \
            --repo "${GITHUB_REPOSITORY}" \
            --title "Desktop image ${GITHUB_REF_NAME#image-}" --latest=false \
            --notes "Prebuilt adf desktop image for linux/amd64 and linux/arm64, built from internal/image at this tag. adf downloads it automatically."
```

- [ ] **Step 2: Check the tag parsing locally**

```sh
for tag in image-v4 image-ubuntu-v1; do
  GITHUB_REF_NAME=$tag sh -c '
    rest="${GITHUB_REF_NAME#image-}"; version="${rest##*v}"
    case "$rest" in v[0-9]*) os=debian; prefix="adf-desktop-v" ;; *) os="${rest%-v*}"; prefix="adf-desktop-${os}-v" ;; esac
    test -f "internal/image/${os}/Dockerfile" && echo "$os $version ${prefix}${version}-linux-arm64.tar"'
done
```

Expected:
```
debian 4 adf-desktop-v4-linux-arm64.tar
ubuntu 1 adf-desktop-ubuntu-v1-linux-arm64.tar
```

- [ ] **Step 3: If Docker is installed, build the Ubuntu image once**

```sh
command -v docker && docker buildx build --platform linux/arm64 --build-arg ADF_IMAGE_VERSION=1 -t adf-ubuntu-check internal/image/ubuntu
```

Expected: the build succeeds (skip this step if `command -v docker` prints nothing).

- [ ] **Step 4: Commit**

```sh
git add .github/workflows/image.yml
git commit -m "Build the image of whichever catalog entry an image tag names

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 4: Prebuilt image names per entry

**Files:**
- Modify: `internal/prebuilt/prebuilt.go` (`Name`, `URL`, new `Tag`)
- Modify: `internal/prebuilt/prebuilt_test.go` (`TestURL`)
- Modify: `cmd/adf/prebuilt.go` (one call)

- [ ] **Step 1: Write the failing test: replace `TestURL` in `internal/prebuilt/prebuilt_test.go`**

```go
func TestURL(t *testing.T) {
	cases := []struct{ os, want string }{
		// Debian keeps the names from before the catalog, so older adf versions find their images.
		{"debian", "https://github.com/CodeGeek04/agent-desktop-fleet/releases/download/image-v3/adf-desktop-v3-linux-arm64.tar.gz"},
		{"ubuntu", "https://github.com/CodeGeek04/agent-desktop-fleet/releases/download/image-ubuntu-v3/adf-desktop-ubuntu-v3-linux-arm64.tar.gz"},
	}
	for _, c := range cases {
		if got := URL(c.os, "3", "arm64"); got != c.want {
			t.Errorf("URL(%q) = %q, want %q", c.os, got, c.want)
		}
	}
}
```

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/prebuilt/`
Expected: FAIL to compile (`too many arguments in call to URL`).

- [ ] **Step 3: Replace `Name` and `URL` in `internal/prebuilt/prebuilt.go`, and add `Tag`**

Replace the existing `Name` and `URL` functions with:

```go
// Name is the release asset for a catalog entry's image version and CPU architecture (amd64
// or arm64). The default entry's name has no OS part, as before the catalog existed, so older
// adf versions still find their images.
func Name(osName, version, arch string) string {
	if osName == image.Default {
		return fmt.Sprintf("adf-desktop-v%s-linux-%s.tar.gz", version, arch)
	}
	return fmt.Sprintf("adf-desktop-%s-v%s-linux-%s.tar.gz", osName, version, arch)
}

// Tag is the GitHub release that holds a catalog entry's image version.
func Tag(osName, version string) string {
	if osName == image.Default {
		return "image-v" + version
	}
	return "image-" + osName + "-v" + version
}

// URL is where that asset is published.
func URL(osName, version, arch string) string {
	return fmt.Sprintf("https://github.com/%s/releases/download/%s/%s", Repo, Tag(osName, version), Name(osName, version, arch))
}
```

Add `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` to its imports.

- [ ] **Step 4: Update the caller in `cmd/adf/prebuilt.go`**

Replace `url := prebuilt.URL(image.Debian.Version, runtime.GOARCH)` with:

```go
	url := prebuilt.URL(image.Default, image.Debian.Version, runtime.GOARCH)
```

- [ ] **Step 5: Run the tests**

Run: `go vet ./... && go test ./internal/prebuilt/ ./cmd/adf/`
Expected: PASS.

- [ ] **Step 6: Commit**

```sh
git add internal/prebuilt/prebuilt.go internal/prebuilt/prebuilt_test.go cmd/adf/prebuilt.go
git commit -m "Name prebuilt images and release tags per catalog entry

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 5: Set labels on a machine

**Files:**
- Modify: `internal/smolvm/client.go` (new `SetLabels`)
- Modify: `internal/smolvm/client_test.go` (`TestLifecycleArgs` case)
- Modify: `internal/fleet/fleet.go` (`Runtime` interface)
- Modify: `internal/fleet/fleettest/fake.go` (new `SetLabels`)

- [ ] **Step 1: Write the failing test: add this case to the `cases` slice in `TestLifecycleArgs` (`internal/smolvm/client_test.go`), after the `"restore"` case**

```go
		{"set labels", func(c *Client) error {
			return c.SetLabels(ctx, "adf-b", map[string]string{"adf.os": "ubuntu", "adf.used": "7"})
		}, []string{"machine", "update", "--error-format", "json", "--name", "adf-b", "--label", "adf.os=ubuntu", "--label", "adf.used=7"}},
```

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/smolvm/`
Expected: FAIL to compile (`c.SetLabels undefined`).

- [ ] **Step 3: Add `SetLabels` to `internal/smolvm/client.go`, after `Restore`**

```go
// SetLabels sets labels on a machine, replacing any values the keys had. Labels are host-side
// metadata, so this works while the machine runs.
func (c *Client) SetLabels(ctx context.Context, name string, labels map[string]string) error {
	args := append([]string{"--name", name}, labelArgs(labels)...)
	_, err := c.machine(ctx, nil, "update", args...)
	return err
}
```

- [ ] **Step 4: Add it to the `Runtime` interface in `internal/fleet/fleet.go`, after `Restore`**

```go
	SetLabels(ctx context.Context, name string, labels map[string]string) error
```

- [ ] **Step 5: Add it to the fake in `internal/fleet/fleettest/fake.go`, at the end of the file**

```go
// SetLabels implements fleet.Runtime. It records "label NAME k=v,...".
func (f *Fake) SetLabels(_ context.Context, name string, labels map[string]string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("label %s %s", name, labelString(labels)))
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("vm not found: %s", name)
	}
	merged := make(map[string]string, len(m.Labels)+len(labels))
	for k, v := range m.Labels {
		merged[k] = v
	}
	for k, v := range labels {
		merged[k] = v
	}
	m.Labels = merged // a new map, so copies List handed out earlier do not change under a reader
	return nil
}
```

- [ ] **Step 6: Run the tests**

Run: `go vet ./... && go test ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```sh
git add internal/smolvm/client.go internal/smolvm/client_test.go internal/fleet/fleet.go internal/fleet/fleettest/fake.go
git commit -m "Add setting labels on a machine to the runtime

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 6: One template per catalog entry

All template code moves from `fleet.go` into a new `template.go` and gains an OS. Callers pass `""` (the default) until their own tasks.

**Files:**
- Create: `internal/fleet/template.go`
- Modify: `internal/fleet/fleet.go`
- Modify: `internal/fleet/fleet_test.go`
- Modify: `cmd/adf/prebuilt.go` (full rewrite), create `cmd/adf/prebuilt_test.go`
- Modify: `cmd/adf/lifecycle.go`, `internal/mcpserver/server.go`, `internal/console/console.go`, `internal/cuaserver/server.go`, `tests/integration/fleet_test.go` (call sites)

- [ ] **Step 1: Update existing tests for the new signatures**

```sh
perl -pi -e 's/EnsureTemplate\(ctx\)/EnsureTemplate(ctx, "")/g; s/WarmTemplate\(ctx\)/WarmTemplate(ctx, "")/g' internal/fleet/fleet_test.go tests/integration/fleet_test.go
```

Then in `internal/fleet/fleet_test.go`:

Replace the `want` list in `TestEnsureTemplateCreatesAndProvisions` with:

```go
	want := []string{
		"create adf-template",
		"start adf-template branchable=true",
		"exec adf-template cat /etc/adf-image-version",
		"exec adf-template cat /etc/adf-base-version",
		"exec adf-template sh -c cat > /tmp/adf-setup.sh",
		"exec adf-template sh /tmp/adf-setup.sh",
		"exec adf-template sh -c echo " + image.Debian.Version + " > /etc/adf-base-version",
		"exec adf-template sh -c cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start",
		"exec adf-template sh -c " + image.Debian.ResetBrowser,
		"exec adf-template sh -c echo " + image.Debian.Version + " > /etc/adf-image-version",
		"exec adf-template sync",
	}
```

Replace `TestEnsureTemplateUsesPrebuiltImage` with:

```go
func TestEnsureTemplateUsesPrebuiltImage(t *testing.T) {
	rt := fleettest.New()
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) { return []byte(image.Debian.Version), nil }
	m := testManager(rt)
	var asked string
	m.PrebuiltImage = func(_ context.Context, o image.OS, progress func(string)) (string, error) {
		asked = o.Name
		progress("downloading the desktop image: 50% of 300 MB")
		return "/cache/adf-desktop.tar.gz", nil
	}
	var msgs []string
	if err := m.EnsureTemplate(WithProgress(ctx, func(msg string) { msgs = append(msgs, msg) }), ""); err != nil {
		t.Fatal(err)
	}
	if asked != image.Default {
		t.Fatalf("asked for the %q image, want %q", asked, image.Default)
	}
	if img := rt.Machines[TemplateName].Image; img != "/cache/adf-desktop.tar.gz" {
		t.Fatalf("template image = %q", img)
	}
	for _, c := range rt.Calls() {
		if strings.Contains(c, "adf-setup.sh") {
			t.Fatal("a prebuilt image must not be provisioned again")
		}
	}
	if !strings.Contains(strings.Join(msgs, " | "), "downloading the desktop image") {
		t.Fatalf("download progress was not forwarded: %q", msgs)
	}
}
```

In `TestEnsureTemplateFallsBackWhenPrebuiltIsUnavailable`, replace the `PrebuiltImage` line and the image check with:

```go
	m.PrebuiltImage = func(context.Context, image.OS, func(string)) (string, error) { return "", errors.New("404 Not Found") }
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if img := rt.Machines[TemplateName].Image; img != image.Debian.Base {
		t.Fatalf("template image = %q, want %q", img, image.Debian.Base)
	}
```

- [ ] **Step 2: Write the new failing tests: append to `internal/fleet/fleet_test.go`**

```go
// guestFiles makes Exec act on a tiny in-memory file system: "cat FILE" reads a file, and
// "sh -c echo VALUE > FILE" writes one. fail, when set, can fail a command line.
func guestFiles(rt *fleettest.Fake, files map[string]string, fail func(cmd string) error) {
	var mu sync.Mutex
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if fail != nil {
			if err := fail(strings.Join(argv, " ")); err != nil {
				return nil, err
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(argv) == 2 && argv[0] == "cat" {
			v, ok := files[argv[1]]
			if !ok {
				return nil, errors.New("cat: " + argv[1] + ": No such file or directory")
			}
			return []byte(v + "\n"), nil
		}
		if len(argv) == 3 && argv[0] == "sh" && strings.HasPrefix(argv[2], "echo ") {
			if v, file, ok := strings.Cut(strings.TrimPrefix(argv[2], "echo "), " > "); ok {
				files[file] = v
			}
		}
		return nil, nil
	}
}

func TestEnsureUbuntuTemplateFinishesItsPrebuiltImage(t *testing.T) {
	rt := fleettest.New()
	files := map[string]string{"/etc/adf-base-version": image.Ubuntu.Version} // as the Dockerfile leaves it
	guestFiles(rt, files, nil)
	m := testManager(rt)
	var asked string
	m.PrebuiltImage = func(_ context.Context, o image.OS, _ func(string)) (string, error) {
		asked = o.Name
		return "/cache/adf-desktop-ubuntu.tar.gz", nil
	}
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	tpl := rt.Machines["adf-template-ubuntu"]
	if asked != "ubuntu" || tpl == nil || tpl.Image != "/cache/adf-desktop-ubuntu.tar.gz" {
		t.Fatalf("asked %q, template %+v", asked, tpl)
	}
	if tpl.Labels[LabelRole] != RoleTemplate || tpl.Labels[LabelOS] != "ubuntu" || tpl.Labels[LabelUsed] == "" {
		t.Fatalf("template labels = %v", tpl.Labels)
	}
	want := []string{
		"create adf-template-ubuntu",
		"start adf-template-ubuntu branchable=true",
		"exec adf-template-ubuntu cat /etc/adf-image-version",
		"exec adf-template-ubuntu cat /etc/adf-base-version",
		"exec adf-template-ubuntu sh -c cat > /tmp/adf-finish.sh",
		"exec adf-template-ubuntu sh /tmp/adf-finish.sh",
		"exec adf-template-ubuntu sh -c cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start",
		"exec adf-template-ubuntu sh -c " + image.Ubuntu.ResetBrowser,
		"exec adf-template-ubuntu sh -c echo " + image.Ubuntu.Version + " > /etc/adf-image-version",
		"exec adf-template-ubuntu sync",
	}
	if got := rt.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("calls:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestEnsureTemplateRetriesOnlyWhatFailed(t *testing.T) {
	rt := fleettest.New()
	files := map[string]string{}
	finishFails := true
	guestFiles(rt, files, func(cmd string) error {
		if cmd == "sh /tmp/adf-finish.sh" && finishFails {
			return errors.New("exit status 100: could not resolve dl.google.com")
		}
		return nil
	})
	m := testManager(rt)
	if err := m.EnsureTemplate(ctx, "ubuntu"); err == nil || !strings.Contains(err.Error(), "dl.google.com") {
		t.Fatalf("err = %v, want the finish script's error", err)
	}
	if files["/etc/adf-base-version"] != image.Ubuntu.Version {
		t.Fatal("setup must be marked done before finish runs")
	}
	finishFails = false
	before := len(rt.Calls())
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	for _, c := range rt.Calls()[before:] {
		if strings.Contains(c, "adf-setup.sh") {
			t.Fatalf("setup ran again: %q", rt.Calls()[before:])
		}
	}
	if files["/etc/adf-image-version"] != image.Ubuntu.Version {
		t.Fatal("the retry must finish the template")
	}
}

func TestEnsureTemplateRejectsUnknownOS(t *testing.T) {
	rt := fleettest.New()
	err := testManager(rt).EnsureTemplate(ctx, "windows")
	if !errors.Is(err, ErrUnknownOS) || !strings.Contains(err.Error(), "debian, ubuntu") {
		t.Fatalf("err = %v, want ErrUnknownOS listing the catalog", err)
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

func TestWarmTemplateMarksOtherTemplatesInUse(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	if err := testManager(rt).WarmTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if !strings.HasPrefix(got[0], "label adf-template-ubuntu adf.used=") {
		t.Fatalf("first call = %q, want the template marked in use", got[0])
	}
	if last := got[len(got)-1]; last != "exec adf-template-ubuntu env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome" {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func TestStartWaitsForTheDesktopsOwnBrowser(t *testing.T) {
	rt := fleettest.New()
	rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: "stopped",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
	if err := testManager(rt).Start(ctx, "u"); err != nil {
		t.Fatal(err)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; last != "exec adf-u env DISPLAY=:1 xdotool search --onlyvisible --class google-chrome" {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func ubuntuTemplate(rt *fleettest.Fake, state string) {
	name := TemplateFor("ubuntu")
	rt.Machines[name] = &smolvm.Machine{Name: name, State: state, Branchable: state == "running",
		Labels: map[string]string{LabelRole: RoleTemplate, LabelOS: "ubuntu", LabelUsed: "1"}}
}
```

- [ ] **Step 3: Run the tests to see them fail**

Run: `go test ./internal/fleet/`
Expected: FAIL to compile (`undefined: ErrUnknownOS`, `undefined: LabelOS`, `too many arguments in call to m.EnsureTemplate`, and so on).

- [ ] **Step 4: Edit `internal/fleet/fleet.go`**

a) Replace the constant block with:

```go
// Names and labels used on the runtime.
const (
	TemplateName  = "adf-template" // the default entry's template; other entries add "-NAME" (see TemplateFor)
	DesktopPrefix = "adf-"
	LabelRole     = "adf.role"
	LabelOS       = "adf.os"   // catalog entry of a template or desktop; desktops without it are image.Default
	LabelUsed     = "adf.used" // unix seconds when a template other than the default was last used
	RoleTemplate  = "template"
	RoleDesktop   = "desktop"
)
```

(`DefaultImage` is gone: each entry's `image.OS.Base` replaces it.)

b) Add to the error `var` block:

```go
	ErrUnknownOS   = errors.New("unknown OS")
```

c) In `Manager`, delete the `Image` field, and replace the `PrebuiltImage` field and the `mu` field with:

```go
	// PrebuiltImage, when set, returns a local file of a catalog entry's prebuilt desktop image
	// for a new template, reporting download progress. An empty path means: build the template
	// from the entry's Base image. On error the template is built from Base too.
	PrebuiltImage func(ctx context.Context, o image.OS, progress func(string)) (string, error)
```

```go
	mu        sync.Mutex             // guards templates
	templates map[string]*sync.Mutex // one lock per template machine (see templateLock)
```

d) In `NewManager`, change `RT: rt, Image: DefaultImage, Log: log,` to `RT: rt, Log: log,`.

e) Delete these functions from `fleet.go` (they move to `template.go`): `ensureBranchSource`, `EnsureTemplate`, `WarmTemplate`, `restartTemplate`, `waitDesktopReady`, `TemplateState`.

f) Replace `find` with a version built on a new `findIn`:

```go
func (m *Manager) find(ctx context.Context, machine string) (*smolvm.Machine, error) {
	ms, err := m.RT.List(ctx)
	if err != nil {
		return nil, err
	}
	return findIn(ms, machine), nil
}

// findIn returns the machine called name in ms, or nil.
func findIn(ms []smolvm.Machine, name string) *smolvm.Machine {
	for i := range ms {
		if ms[i].Name == name {
			return &ms[i]
		}
	}
	return nil
}
```

g) In `CreateDesktop`, change `if err := m.WarmTemplate(ctx); err != nil {` to `if err := m.WarmTemplate(ctx, image.Default); err != nil {`.

h) In `Start`, change both `return m.waitDesktopReady(ctx, mc.Name)` lines to:

```go
		return m.waitDesktopReady(ctx, mc.Name, osOf(*mc).WindowClass)
```

(the second one, at the end of the function, is not indented inside a `case`: `return m.waitDesktopReady(ctx, mc.Name, osOf(*mc).WindowClass)`).

i) In `Restore`, change `if err := m.waitDesktopReady(ctx, machine); err != nil {` to:

```go
	if err := m.waitDesktopReady(ctx, machine, image.Debian.WindowClass); err != nil {
```

(Task 8 replaces this with the restored desktop's own entry.)

- [ ] **Step 5: Create `internal/fleet/template.go`**

```go
package fleet

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// TemplateFor returns the machine name of a catalog entry's template. The default entry keeps
// the name adf used before the catalog existed, so existing templates carry on.
func TemplateFor(osName string) string {
	if osName == image.Default {
		return TemplateName
	}
	return TemplateName + "-" + osName
}

// lookupOS resolves a catalog entry; an empty name means image.Default.
func lookupOS(name string) (image.OS, error) {
	o, ok := image.Lookup(name)
	if !ok {
		return image.OS{}, fmt.Errorf("%w %q: choose one of %s", ErrUnknownOS, name, strings.Join(image.Names(), ", "))
	}
	return o, nil
}

// osOf returns a machine's catalog entry from its adf.os label. Machines made before the
// catalog have no label and are the default entry, as are entries this adf does not know.
func osOf(mc smolvm.Machine) image.OS {
	if o, ok := image.Lookup(mc.Labels[LabelOS]); ok {
		return o
	}
	o, _ := image.Lookup(image.Default)
	return o
}

// templateLock returns the lock that serializes work on one template. Tool calls may arrive
// concurrently, and building one entry's template must not hold up creates from another.
func (m *Manager) templateLock(name string) *sync.Mutex {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.templates == nil {
		m.templates = map[string]*sync.Mutex{}
	}
	l, ok := m.templates[name]
	if !ok {
		l = &sync.Mutex{}
		m.templates[name] = l
	}
	return l
}

func unixNow() string { return strconv.FormatInt(time.Now().Unix(), 10) }

// touchTemplate records that a template other than the default's is in use now, so the idle
// loop leaves it running (see StopIdleTemplates).
func (m *Manager) touchTemplate(ctx context.Context, o image.OS, name string) error {
	if o.Name == image.Default {
		return nil
	}
	if err := m.RT.SetLabels(ctx, name, map[string]string{LabelUsed: unixNow()}); err != nil {
		return fmt.Errorf("mark template %s in use: %w", name, err)
	}
	return nil
}

// ensureBranchSource leaves the template running with --branchable.
func (m *Manager) ensureBranchSource(ctx context.Context, t *smolvm.Machine) error {
	if t.State == "running" && t.Branchable {
		return nil
	}
	if t.State == "running" {
		if err := m.RT.Stop(ctx, t.Name); err != nil {
			return fmt.Errorf("stop template: %w", err)
		}
	}
	m.logf(ctx, "starting template %s (the first start downloads the base image)", t.Name)
	if err := m.RT.Start(ctx, t.Name, true); err != nil {
		return fmt.Errorf("start template: %w", err)
	}
	return nil
}

// EnsureTemplate creates and provisions a catalog entry's template if needed (osName; empty
// means image.Default) and leaves it running as a branch source.
func (m *Manager) EnsureTemplate(ctx context.Context, osName string) error {
	o, err := lookupOS(osName)
	if err != nil {
		return err
	}
	name := TemplateFor(o.Name)
	lock := m.templateLock(name)
	lock.Lock()
	defer lock.Unlock()
	t, err := m.find(ctx, name)
	if err != nil {
		return err
	}
	if t == nil {
		img := o.Base
		if m.PrebuiltImage != nil {
			path, err := m.PrebuiltImage(ctx, o, func(msg string) { m.logf(ctx, "%s", msg) })
			switch {
			case err != nil:
				m.logf(ctx, "prebuilt desktop image unavailable (%v); building it from %s instead", err, o.Base)
			case path != "":
				img = path
			}
		}
		m.logf(ctx, "creating template %s from %s", name, img)
		labels := map[string]string{LabelRole: RoleTemplate, LabelOS: o.Name}
		if o.Name != image.Default {
			labels[LabelUsed] = unixNow()
		}
		err := m.RT.Create(ctx, smolvm.CreateOpts{
			Name: name, Image: img, CPUs: 2, MemoryMiB: 2048, OverlayGiB: 8, Net: true, Labels: labels,
		})
		if err != nil {
			return fmt.Errorf("create template: %w", err)
		}
		t = &smolvm.Machine{Name: name, State: "stopped", Labels: labels}
	} else if err := m.touchTemplate(ctx, o, name); err != nil {
		return err
	}
	if err := m.ensureBranchSource(ctx, t); err != nil {
		return err
	}
	return m.provision(ctx, o, name)
}

type step struct {
	stdin string
	argv  []string
}

func (m *Manager) runSteps(ctx context.Context, machine string, steps ...step) error {
	for _, s := range steps {
		var in io.Reader
		if s.stdin != "" {
			in = strings.NewReader(s.stdin)
		}
		if _, err := m.RT.Exec(ctx, machine, in, s.argv...); err != nil {
			return fmt.Errorf("provision template (%s): %w", strings.Join(s.argv, " "), err)
		}
	}
	return nil
}

// versionIs reports whether file in the guest holds want.
func (m *Manager) versionIs(ctx context.Context, machine, file, want string) bool {
	out, err := m.RT.Exec(ctx, machine, nil, "cat", file)
	return err == nil && strings.TrimSpace(string(out)) == want
}

// provision installs a catalog entry's desktop into its running template, skipping what is
// done: /etc/adf-image-version marks a finished template, and /etc/adf-base-version marks one
// whose Setup already ran (a prebuilt image, or an earlier attempt whose Finish failed).
func (m *Manager) provision(ctx context.Context, o image.OS, name string) error {
	if m.versionIs(ctx, name, "/etc/adf-image-version", o.Version) {
		return nil
	}
	if !m.versionIs(ctx, name, "/etc/adf-base-version", o.Version) {
		m.logf(ctx, "installing desktop packages (one time, about 1 to 2 minutes)")
		err := m.runSteps(ctx, name,
			step{o.Setup, []string{"sh", "-c", "cat > /tmp/adf-setup.sh"}},
			step{"", []string{"sh", "/tmp/adf-setup.sh"}},
			step{"", []string{"sh", "-c", "echo " + o.Version + " > /etc/adf-base-version"}},
		)
		if err != nil {
			return err
		}
	}
	if o.Finish != "" {
		m.logf(ctx, "finishing the %s desktop on this computer (one time, about a minute)", o.Name)
		err := m.runSteps(ctx, name,
			step{o.Finish, []string{"sh", "-c", "cat > /tmp/adf-finish.sh"}},
			step{"", []string{"sh", "/tmp/adf-finish.sh"}},
		)
		if err != nil {
			return err
		}
	}
	return m.runSteps(ctx, name,
		step{o.Start, []string{"sh", "-c", "cat > /usr/local/bin/desktop-start && chmod 755 /usr/local/bin/desktop-start"}},
		step{"", []string{"sh", "-c", o.ResetBrowser}},
		step{"", []string{"sh", "-c", "echo " + o.Version + " > /etc/adf-image-version"}},
		// Flush to disk now: a forced stop (see restartTemplate) loses writes the guest has not synced,
		// and a template left with an empty desktop-start could not start its desktop.
		step{"", []string{"sync"}},
	)
}

// WarmTemplate makes sure a catalog entry's template runs as a branch source with its desktop
// up, so every branch starts with a ready desktop.
func (m *Manager) WarmTemplate(ctx context.Context, osName string) error {
	o, err := lookupOS(osName)
	if err != nil {
		return err
	}
	name := TemplateFor(o.Name)
	lock := m.templateLock(name)
	lock.Lock()
	defer lock.Unlock()
	t, err := m.find(ctx, name)
	if err != nil {
		return err
	}
	if t == nil {
		return fmt.Errorf("no %s desktop template yet: run 'adf init --os %s' first", o.Name, o.Name)
	}
	if err := m.touchTemplate(ctx, o, name); err != nil {
		return err
	}
	if err := m.ensureBranchSource(ctx, t); err != nil {
		return err
	}
	_, err = m.RT.Exec(ctx, name, nil, "desktop-start")
	var se *smolvm.Error
	if errors.As(err, &se) {
		// smolvm itself refused, rather than the script failing inside the guest. A template
		// left running by an older smolvm does this after an upgrade ("image not found").
		// Desktops branched from it keep running when it restarts, so restart it once.
		m.logf(ctx, "the template did not take a command (%v); restarting it", err)
		if rerr := m.restartTemplate(ctx, name); rerr != nil {
			return fmt.Errorf("start template desktop: %w (restarting the template also failed: %v)", err, rerr)
		}
		_, err = m.RT.Exec(ctx, name, nil, "desktop-start")
	}
	if err != nil {
		return fmt.Errorf("start template desktop: %w", err)
	}
	return m.waitDesktopReady(ctx, name, o.WindowClass)
}

// restartTemplate stops a template, forcing it when a clean stop fails, and starts it again as
// a branch source. The template holds no work of its own: everything it needs is provisioned
// on its disk, which a forced stop keeps.
func (m *Manager) restartTemplate(ctx context.Context, name string) error {
	if err := m.RT.Stop(ctx, name); err != nil {
		m.logf(ctx, "stopping the template failed (%v); forcing it", err)
		if err := m.RT.ForceStop(ctx, name); err != nil {
			return fmt.Errorf("stop template: %w", err)
		}
	}
	if err := m.RT.Start(ctx, name, true); err != nil {
		return fmt.Errorf("start template: %w", err)
	}
	return nil
}

// waitDesktopReady polls until the browser (X window class) has a visible window. If the
// first poll already succeeds the desktop was warm and no settle time is added.
func (m *Manager) waitDesktopReady(ctx context.Context, machine, class string) error {
	deadline := time.Now().Add(m.ReadyTimeout)
	for attempt := 1; ; attempt++ {
		_, err := m.RT.Exec(ctx, machine, nil,
			"env", "DISPLAY="+image.Display, "xdotool", "search", "--onlyvisible", "--class", class)
		if err == nil {
			if attempt == 1 {
				return nil
			}
			return sleepCtx(ctx, m.Settle)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("desktop in %s not ready after %s: %w", machine, m.ReadyTimeout, err)
		}
		if err := sleepCtx(ctx, m.Poll); err != nil {
			return err
		}
	}
}

// TemplateState returns the default entry's template state, or "missing" before the first build.
func (m *Manager) TemplateState(ctx context.Context) (string, error) {
	t, err := m.find(ctx, TemplateName)
	if err != nil {
		return "", err
	}
	if t == nil {
		return "missing", nil
	}
	return t.State, nil
}
```

- [ ] **Step 6: Replace `cmd/adf/prebuilt.go`**

```go
package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/prebuilt"
)

// prebuiltImage picks where a new template's image comes from. By default it is the release
// asset for the catalog entry's image version and this CPU, downloaded once into the user
// cache. ADF_IMAGE (the default entry) and ADF_IMAGE_<NAME> (other entries, such as
// ADF_IMAGE_UBUNTU) override it: "build" builds from the entry's base image, an http(s) URL
// downloads that file, and anything else is used as a local image file.
func prebuiltImage() func(context.Context, image.OS, func(string)) (string, error) {
	cache, cacheErr := os.UserCacheDir()
	return func(ctx context.Context, o image.OS, progress func(string)) (string, error) {
		override := os.Getenv(imageEnv(o.Name))
		isURL := strings.HasPrefix(override, "http://") || strings.HasPrefix(override, "https://")
		switch {
		case override == "build":
			return "", nil
		case override != "" && !isURL:
			return override, nil
		}
		url := prebuilt.URL(o.Name, o.Version, runtime.GOARCH)
		if override != "" {
			url = override
		}
		if cacheErr != nil {
			return "", cacheErr
		}
		f := &prebuilt.Fetcher{CacheDir: filepath.Join(cache, "adf", "images")}
		return f.Get(ctx, url, progress)
	}
}

// imageEnv is the variable that overrides a catalog entry's image.
func imageEnv(osName string) string {
	if osName == image.Default {
		return "ADF_IMAGE"
	}
	return "ADF_IMAGE_" + strings.ToUpper(osName)
}
```

- [ ] **Step 7: Create `cmd/adf/prebuilt_test.go`**

```go
package main

import (
	"context"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
)

func TestImageEnv(t *testing.T) {
	if got := imageEnv("debian"); got != "ADF_IMAGE" {
		t.Errorf("imageEnv(debian) = %q", got)
	}
	if got := imageEnv("ubuntu"); got != "ADF_IMAGE_UBUNTU" {
		t.Errorf("imageEnv(ubuntu) = %q", got)
	}
}

func TestPrebuiltImageOverrides(t *testing.T) {
	t.Setenv("ADF_IMAGE", "build")
	t.Setenv("ADF_IMAGE_UBUNTU", "/images/ubuntu.tar.gz")
	get := prebuiltImage()
	if path, err := get(context.Background(), image.Debian, nil); err != nil || path != "" {
		t.Fatalf("ADF_IMAGE=build: path %q, err %v; want an empty path (build from the base image)", path, err)
	}
	if path, err := get(context.Background(), image.Ubuntu, nil); err != nil || path != "/images/ubuntu.tar.gz" {
		t.Fatalf("ADF_IMAGE_UBUNTU: path %q, err %v", path, err)
	}
}
```

- [ ] **Step 8: Update the other call sites to pass the default entry**

- `cmd/adf/lifecycle.go` (init command): `a.fleet.EnsureTemplate(cmd.Context())` becomes `a.fleet.EnsureTemplate(cmd.Context(), "")`, and `a.fleet.WarmTemplate(cmd.Context())` becomes `a.fleet.WarmTemplate(cmd.Context(), "")`.
- `internal/mcpserver/server.go` (`ensureTemplate`): `t.fleet.EnsureTemplate(ctx)` becomes `t.fleet.EnsureTemplate(ctx, "")`.
- `internal/console/console.go` (`handleCreate`): `s.fleet.EnsureTemplate(r.Context())` becomes `s.fleet.EnsureTemplate(r.Context(), "")`.
- `internal/cuaserver/server.go` (`ensureTemplate`): `s.fleet.EnsureTemplate(ctx)` becomes `s.fleet.EnsureTemplate(ctx, "")`.

- [ ] **Step 9: Run all tests and vet, including the integration build**

Run: `gofmt -l internal cmd tests && go vet ./... && go vet -tags integration ./... && go test -race ./...`
Expected: no gofmt output; PASS everywhere.

- [ ] **Step 10: Commit**

```sh
git add internal/fleet/template.go internal/fleet/fleet.go internal/fleet/fleet_test.go cmd/adf/prebuilt.go cmd/adf/prebuilt_test.go \
  cmd/adf/lifecycle.go internal/mcpserver/server.go internal/console/console.go internal/cuaserver/server.go tests/integration/fleet_test.go
git commit -m "Keep one template per catalog entry, finishing Chrome on this computer

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 7: Desktops carry their OS

**Files:**
- Modify: `internal/fleet/fleet.go` (`ValidateName`, `Desktop`, `CreateDesktop`, `List`, `checkCapacity`, new `labeledOS`)
- Modify: `internal/fleet/fleet_test.go`
- Modify call sites: `internal/mcpserver/lifecycle.go`, `internal/console/console.go`, `internal/cuaserver/vms.go`, `cmd/adf/lifecycle.go`, `tests/integration/fleet_test.go`

- [ ] **Step 1: Update existing tests for the new signature and field**

```sh
perl -pi -e 's/CreateDesktop\(ctx, ("[^"]*"|fmt\.Sprintf\([^)]*\)|\w+)\)/CreateDesktop(ctx, $1, "")/g' internal/fleet/fleet_test.go tests/integration/fleet_test.go
grep -rn 'CreateDesktop(ctx, [^,]*)$\|CreateDesktop(ctx, [^,]*);' internal/fleet/fleet_test.go tests/integration/fleet_test.go
```

Expected: the `grep` prints nothing (every call now has three arguments; `tests/integration/fleet_test.go` has `m.CreateDesktop(ctx, n)`, which the `\w+` branch covers).

Then in `internal/fleet/fleet_test.go`:
- In `TestCreateDesktopBranchesFromTemplate`, the expected desktop becomes `Desktop{Name: "a", Machine: "adf-a", State: "running", OS: "debian"}` and the expected last call becomes `"branch adf-template->adf-a adf.os=debian,adf.role=desktop"`.
- In `TestListReturnsOnlyDesktopsSorted`, `want` becomes `[]Desktop{{"a", "adf-a", "running", "debian"}, {"b", "adf-b", "stopped", "debian"}}`.
- In `TestValidateName`, add `"template-ubuntu"` to the `bad` list.

- [ ] **Step 2: Write the new failing tests: append to `internal/fleet/fleet_test.go`**

```go
func TestCreateUbuntuDesktop(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "running")
	d, err := testManager(rt).CreateDesktop(ctx, "u", "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	if d != (Desktop{Name: "u", Machine: "adf-u", State: "running", OS: "ubuntu"}) {
		t.Fatalf("desktop = %+v", d)
	}
	got := rt.Calls()
	if !strings.HasPrefix(got[0], "label adf-template-ubuntu adf.used=") {
		t.Fatalf("first call = %q, want the template marked in use", got[0])
	}
	if last := got[len(got)-1]; last != "branch adf-template-ubuntu->adf-u adf.os=ubuntu,adf.role=desktop" {
		t.Fatalf("last call = %q", last)
	}
}

func TestCreateRejectsUnknownOS(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	_, err := testManager(rt).CreateDesktop(ctx, "a", "windows")
	if !errors.Is(err, ErrUnknownOS) {
		t.Fatalf("err = %v, want ErrUnknownOS", err)
	}
	if len(rt.Calls()) != 0 {
		t.Fatalf("calls = %q, want none", rt.Calls())
	}
}

func TestCreateNeedsRoomForAStoppedTemplate(t *testing.T) {
	rt := fleettest.New()
	ubuntuTemplate(rt, "stopped")
	m := testManager(rt)
	// Room for one desktop beyond the reserve, but not for the template as well.
	m.Host = func() (host.Stats, error) {
		return host.Stats{TotalMemBytes: 8 << 30, AvailableMemBytes: m.Limits.ReserveBytes + m.Limits.DesktopBytes*3/2}, nil
	}
	_, err := m.CreateDesktop(ctx, "u", "ubuntu")
	if !errors.Is(err, ErrNoCapacity) || !strings.Contains(err.Error(), "template") {
		t.Fatalf("err = %v, want ErrNoCapacity that mentions the template", err)
	}
	ubuntuTemplate(rt, "running")
	if _, err := m.CreateDesktop(ctx, "u", "ubuntu"); err != nil {
		t.Fatalf("with the template running, room for one desktop is enough: %v", err)
	}
}

func TestListReportsEachDesktopsOS(t *testing.T) {
	rt := fleettest.New()
	desktopIn(rt, "old", "running") // made before the catalog: no adf.os label
	rt.Machines["adf-u"] = &smolvm.Machine{Name: "adf-u", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: "ubuntu"}}
	ds, err := testManager(rt).List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, d := range ds {
		got[d.Name] = d.OS
	}
	if got["old"] != "debian" || got["u"] != "ubuntu" {
		t.Fatalf("OS by desktop = %v", got)
	}
}
```

- [ ] **Step 3: Run the tests to see them fail**

Run: `go test ./internal/fleet/`
Expected: FAIL to compile (`too many arguments in call to m.CreateDesktop`, `unknown field OS`).

- [ ] **Step 4: Edit `internal/fleet/fleet.go`**

a) In `ValidateName`, replace the `if name == "template"` block with:

```go
	if name == "template" || strings.HasPrefix(name, "template-") {
		// "template-ubuntu" would map to the machine adf-template-ubuntu, a template's name.
		return fmt.Errorf("%w %q: names starting with template are reserved", ErrInvalidName, name)
	}
```

b) Add `OS` to `Desktop` (the struct now lives after `TemplateFor`'s move; it is still in `fleet.go`):

```go
// Desktop is one agent desktop.
type Desktop struct {
	Name    string // user-facing name, such as "a"
	Machine string // runtime machine name, such as "adf-a"
	State   string // runtime state, such as "running" or "stopped"
	OS      string // catalog entry, such as "debian" or "ubuntu"
}
```

c) Replace `CreateDesktop` with:

```go
// CreateDesktop branches a new running desktop from the warm template of a catalog entry
// (osName; empty means image.Default).
func (m *Manager) CreateDesktop(ctx context.Context, name, osName string) (Desktop, error) {
	if err := ValidateName(name); err != nil {
		return Desktop{}, err
	}
	o, err := lookupOS(osName)
	if err != nil {
		return Desktop{}, err
	}
	machine, template := DesktopPrefix+name, TemplateFor(o.Name)
	ms, err := m.RT.List(ctx)
	if err != nil {
		return Desktop{}, err
	}
	if findIn(ms, machine) != nil {
		return Desktop{}, fmt.Errorf("%w: %q", ErrExists, name)
	}
	need := 1
	if t := findIn(ms, template); t == nil || t.State != "running" {
		need = 2 // the template starts as well
	}
	if err := m.checkCapacity(ctx, need); err != nil {
		return Desktop{}, err
	}
	if err := m.WarmTemplate(ctx, o.Name); err != nil {
		return Desktop{}, err
	}
	err = m.RT.Branch(ctx, smolvm.BranchOpts{
		From: template, Name: machine, Labels: map[string]string{LabelRole: RoleDesktop, LabelOS: o.Name},
	})
	if err != nil {
		return Desktop{}, fmt.Errorf("branch desktop %q: %w", name, err)
	}
	return Desktop{Name: name, Machine: machine, State: "running", OS: o.Name}, nil
}
```

d) In `List`, change the `append` to:

```go
		out = append(out, Desktop{Name: strings.TrimPrefix(mc.Name, DesktopPrefix), Machine: mc.Name, State: mc.State, OS: labeledOS(mc)})
```

e) Add next to `isDesktop`:

```go
// labeledOS is a machine's catalog entry as its label records it. Desktops made before the
// catalog have no label and are the default entry.
func labeledOS(mc smolvm.Machine) string {
	if v := mc.Labels[LabelOS]; v != "" {
		return v
	}
	return image.Default
}
```

f) Replace `checkCapacity` with a version that takes how many desktop budgets must fit:

```go
// checkCapacity refuses a new or waking desktop that would overload the host. need is how
// many desktop budgets must fit: 2 when a template has to start as well.
func (m *Manager) checkCapacity(ctx context.Context, need int) error {
	if m.Limits.MaxRunning > 0 {
		ms, err := m.RT.List(ctx)
		if err != nil {
			return err
		}
		running := 0
		for _, mc := range ms {
			if isDesktop(mc) && mc.State == "running" {
				running++
			}
		}
		if running >= m.Limits.MaxRunning {
			return fmt.Errorf("%w: %d desktops are running and the limit is %d; stop, pause or delete one you no longer need, or raise ADF_MAX_DESKTOPS",
				ErrNoCapacity, running, m.Limits.MaxRunning)
		}
	}
	if m.Host == nil {
		return nil
	}
	hs, err := m.Host()
	if err != nil {
		return nil // a failed probe must not block work
	}
	want := int64(need) * m.Limits.DesktopBytes
	if hs.AvailableMemBytes < m.Limits.ReserveBytes+want {
		what := fmt.Sprintf("another desktop (about %s)", HumanBytes(want))
		if need > 1 {
			what = fmt.Sprintf("another desktop plus starting its template (about %s)", HumanBytes(want))
		}
		return fmt.Errorf("%w: %s of memory is available and %s stays reserved for the computer itself, so %s would overload it; stop or delete desktops you no longer need (list_desktops shows them)",
			ErrNoCapacity, HumanBytes(hs.AvailableMemBytes), HumanBytes(m.Limits.ReserveBytes), what)
	}
	return nil
}
```

g) Change the two `m.checkCapacity(ctx)` calls in `Start` and the one in `Restore` to `m.checkCapacity(ctx, 1)`.

- [ ] **Step 5: Update the callers (each passes the default for now)**

- `internal/mcpserver/lifecycle.go` (`createDesktop`): `t.fleet.CreateDesktop(ctx, in.Name)` becomes `t.fleet.CreateDesktop(ctx, in.Name, "")`.
- `internal/console/console.go` (`handleCreate`): `s.fleet.CreateDesktop(r.Context(), body.Name)` becomes `s.fleet.CreateDesktop(r.Context(), body.Name, "")`.
- `internal/cuaserver/vms.go` (`createDesktop`): both `s.fleet.CreateDesktop(ctx, name)` become `s.fleet.CreateDesktop(ctx, name, "")`.
- `cmd/adf/lifecycle.go` (create command): `a.fleet.CreateDesktop(cmd.Context(), name)` becomes `a.fleet.CreateDesktop(cmd.Context(), name, "")`.

- [ ] **Step 6: Run all tests**

Run: `gofmt -l internal cmd tests && go vet ./... && go vet -tags integration ./... && go test -race ./...`
Expected: no gofmt output; PASS everywhere.

- [ ] **Step 7: Commit**

```sh
git add internal/fleet/fleet.go internal/fleet/fleet_test.go internal/mcpserver/lifecycle.go internal/console/console.go \
  internal/cuaserver/vms.go cmd/adf/lifecycle.go tests/integration/fleet_test.go
git commit -m "Create desktops from a chosen catalog entry and report each desktop's OS

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 8: Restore keeps the OS

**Files:**
- Modify: `internal/fleet/fleet.go` (`Restore`, new `restoredOS`)
- Modify: `internal/fleet/fleet_test.go`
- Modify: `cmd/adf/save.go` (restore output)

- [ ] **Step 1: Update `TestRestoreCreatesAndStartsADesktop` in `internal/fleet/fleet_test.go`**

The expected desktop becomes `Desktop{Name: "b", Machine: "adf-b", State: "running", OS: "debian"}`, and `want` becomes:

```go
	want := []string{
		"restore adf-b from /s/a.checkpoint adf.role=desktop",
		"start adf-b branchable=false",
		"exec adf-b sh -c cat /etc/adf-os 2>/dev/null || true",
		"label adf-b adf.os=debian",
		"exec adf-b env DISPLAY=" + image.Display + " xdotool search --onlyvisible --class firefox",
	}
```

- [ ] **Step 2: Append the new failing tests**

```go
// guestOS makes the guest's /etc/adf-os say name.
func guestOS(rt *fleettest.Fake, name string) {
	rt.ExecFunc = func(_, _ string, argv []string) ([]byte, error) {
		if strings.Contains(strings.Join(argv, " "), "/etc/adf-os") {
			return []byte(name + "\n"), nil
		}
		return nil, nil
	}
}

func TestRestoreKeepsTheDesktopsOS(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, "ubuntu")
	d, err := testManager(rt).Restore(ctx, "/s/u.checkpoint", "u")
	if err != nil {
		t.Fatal(err)
	}
	if d.OS != "ubuntu" || rt.Machines["adf-u"].Labels[LabelOS] != "ubuntu" {
		t.Fatalf("desktop = %+v, labels = %v", d, rt.Machines["adf-u"].Labels)
	}
	got := rt.Calls()
	if last := got[len(got)-1]; !strings.HasSuffix(last, "--class google-chrome") {
		t.Fatalf("last call = %q, want a wait for Chrome", last)
	}
}

func TestRestoreOfAnUnknownOSRemovesTheDesktop(t *testing.T) {
	rt := fleettest.New()
	guestOS(rt, "plan9")
	_, err := testManager(rt).Restore(ctx, "/s/p.checkpoint", "p")
	if err == nil || !strings.Contains(err.Error(), "upgrade adf") {
		t.Fatalf("err = %v, want advice to upgrade adf", err)
	}
	if _, ok := rt.Machines["adf-p"]; ok {
		t.Fatal("the half-restored desktop must be removed")
	}
}
```

- [ ] **Step 3: Run the tests to see them fail**

Run: `go test ./internal/fleet/ -run Restore`
Expected: FAIL (`TestRestoreCreatesAndStartsADesktop` calls differ; `TestRestoreKeepsTheDesktopsOS` gets OS ""; `TestRestoreOfAnUnknownOSRemovesTheDesktop` gets no error).

- [ ] **Step 4: In `Restore` (`internal/fleet/fleet.go`), replace everything after the `RT.Start` block**

The tail of `Restore`, starting at `if err := m.waitDesktopReady(ctx, machine, image.Debian.WindowClass); err != nil {`, becomes:

```go
	o, err := m.restoredOS(ctx, machine)
	if err == nil {
		err = m.RT.SetLabels(ctx, machine, map[string]string{LabelOS: o.Name})
	}
	if err != nil {
		_ = m.RT.Delete(ctx, machine, false) // leave nothing half made
		return Desktop{}, fmt.Errorf("restore %q: %w", name, err)
	}
	if err := m.waitDesktopReady(ctx, machine, o.WindowClass); err != nil {
		return Desktop{}, err
	}
	return Desktop{Name: name, Machine: machine, State: "running", OS: o.Name}, nil
}

// restoredOS reads a restored desktop's catalog entry from /etc/adf-os. smolvm checkpoints do
// not keep labels, so the guest is the only record. Debian desktops made before the catalog
// have no such file and are the default entry.
func (m *Manager) restoredOS(ctx context.Context, machine string) (image.OS, error) {
	out, err := m.RT.Exec(ctx, machine, nil, "sh", "-c", "cat /etc/adf-os 2>/dev/null || true")
	if err != nil {
		return image.OS{}, fmt.Errorf("read /etc/adf-os: %w", err)
	}
	name := strings.TrimSpace(string(out))
	o, ok := image.Lookup(name)
	if !ok {
		return image.OS{}, fmt.Errorf("this checkpoint holds a %s desktop, which this version of adf does not know; upgrade adf", name)
	}
	return o, nil
}
```

Also add to `Restore`'s doc comment: `The restored desktop keeps its catalog entry (OS).`

- [ ] **Step 5: Print the OS in `adf restore` (`cmd/adf/save.go`)**

Replace the block from `begin := time.Now()` to the `fmt.Fprintf(... "restored %s from %s in %s\n" ...)` line with:

```go
			begin := time.Now()
			var d fleet.Desktop
			if err := a.record(name, "restore_desktop", path, func() (err error) {
				d, err = a.fleet.Restore(cmd.Context(), path, name)
				return err
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "restored %s (%s) from %s in %s\n", name, d.OS, path, time.Since(begin).Round(10*time.Millisecond))
```

- [ ] **Step 6: Run all tests**

Run: `go vet ./... && go test -race ./...`
Expected: PASS.

- [ ] **Step 7: Commit**

```sh
git add internal/fleet/fleet.go internal/fleet/fleet_test.go cmd/adf/save.go
git commit -m "Keep a desktop's OS through save and restore

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 9: Template status and idle templates

**Files:**
- Modify: `internal/fleet/template.go` (new `TemplateStatus`, `Templates`, `templatesIn`, `StopIdleTemplates`, `templateIdle`)
- Modify: `internal/fleet/fleet.go` (`Capacity` gets `Templates`)
- Modify: `internal/fleet/fleet_test.go`
- Modify: `cmd/adf/limits.go`, `cmd/adf/mcp.go`, `cmd/adf/cua.go`

- [ ] **Step 1: Write the failing tests: append to `internal/fleet/fleet_test.go`**

```go
func TestTemplatesReportsEveryEntry(t *testing.T) {
	rt := fleettest.New()
	warmTemplate(rt)
	ts, err := testManager(rt).Templates(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []TemplateStatus{{OS: "debian", State: "running"}, {OS: "ubuntu", State: "missing"}}
	if !reflect.DeepEqual(ts, want) {
		t.Fatalf("templates = %+v, want %+v", ts, want)
	}
	c, err := testManager(rt).Capacity(ctx)
	if err != nil || !reflect.DeepEqual(c.Templates, want) {
		t.Fatalf("capacity templates = %+v (err %v), want %+v", c.Templates, err, want)
	}
}

func TestStopIdleTemplates(t *testing.T) {
	now := time.Now()
	cases := []struct {
		name     string
		used     string // adf.used label of the Ubuntu template; "" means none
		state    string
		idle     time.Duration
		wantStop bool
	}{
		{"idle", strconv.FormatInt(now.Add(-20*time.Minute).Unix(), 10), "running", 10 * time.Minute, true},
		{"recently used", strconv.FormatInt(now.Add(-time.Minute).Unix(), 10), "running", 10 * time.Minute, false},
		{"never marked", "", "running", 10 * time.Minute, true},
		{"already stopped", "1", "stopped", 10 * time.Minute, false},
		{"turned off", "1", "running", 0, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rt := fleettest.New()
			rt.Machines[TemplateName] = &smolvm.Machine{Name: TemplateName, State: "running", Branchable: true,
				Labels: map[string]string{LabelRole: RoleTemplate}} // the default template is never stopped
			ubuntuTemplate(rt, c.state)
			if c.used == "" {
				delete(rt.Machines["adf-template-ubuntu"].Labels, LabelUsed)
			} else {
				rt.Machines["adf-template-ubuntu"].Labels[LabelUsed] = c.used
			}
			stopped, err := testManager(rt).StopIdleTemplates(ctx, c.idle, now)
			if err != nil {
				t.Fatal(err)
			}
			wantCalls := []string(nil)
			wantStopped := []string(nil)
			if c.wantStop {
				wantCalls, wantStopped = []string{"stop adf-template-ubuntu"}, []string{"ubuntu"}
			}
			if !reflect.DeepEqual(rt.Calls(), wantCalls) || !reflect.DeepEqual(stopped, wantStopped) {
				t.Fatalf("calls = %q, stopped = %q; want %q, %q", rt.Calls(), stopped, wantCalls, wantStopped)
			}
		})
	}
}
```

```go
func TestStopIdleTemplatesLeavesDesktopsAlone(t *testing.T) {
	rt := fleettest.New()
	// A desktop named template-ubuntu, made before such names were reserved.
	rt.Machines["adf-template-ubuntu"] = &smolvm.Machine{Name: "adf-template-ubuntu", State: "running",
		Labels: map[string]string{LabelRole: RoleDesktop}}
	stopped, err := testManager(rt).StopIdleTemplates(ctx, time.Minute, time.Now())
	if err != nil || len(stopped) != 0 || len(rt.Calls()) != 0 {
		t.Fatalf("stopped = %q, calls = %q, err = %v", stopped, rt.Calls(), err)
	}
}
```

Add `"strconv"` to the test file's imports.

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/fleet/`
Expected: FAIL to compile (`undefined: TemplateStatus`, `m.Templates undefined`, `m.StopIdleTemplates undefined`, `c.Templates undefined`).

- [ ] **Step 3: Append to `internal/fleet/template.go`**

```go
// TemplateStatus is one catalog entry's template.
type TemplateStatus struct {
	OS    string `json:"os"`
	State string `json:"state"` // "missing" before the first build, else the runtime state
}

// Templates reports every catalog entry's template, in catalog order.
func (m *Manager) Templates(ctx context.Context) ([]TemplateStatus, error) {
	ms, err := m.RT.List(ctx)
	if err != nil {
		return nil, err
	}
	return templatesIn(ms), nil
}

func templatesIn(ms []smolvm.Machine) []TemplateStatus {
	out := make([]TemplateStatus, 0, len(image.Catalog))
	for _, o := range image.Catalog {
		st := TemplateStatus{OS: o.Name, State: "missing"}
		if t := findIn(ms, TemplateFor(o.Name)); t != nil {
			st.State = t.State
		}
		out = append(out, st)
	}
	return out
}

// StopIdleTemplates stops the running templates of entries other than the default that no
// create has used for idle, and reports those entries. The default template keeps running, so
// most creates stay fast. Desktops branched from a template keep running when it stops; the
// next create from it starts it again, which takes a few seconds more. idle 0 does nothing.
func (m *Manager) StopIdleTemplates(ctx context.Context, idle time.Duration, now time.Time) ([]string, error) {
	if idle <= 0 {
		return nil, nil
	}
	ms, err := m.RT.List(ctx)
	if err != nil {
		return nil, err
	}
	var stopped []string
	for _, o := range image.Catalog {
		name := TemplateFor(o.Name)
		if o.Name == image.Default || !templateIdle(findIn(ms, name), idle, now) {
			continue
		}
		lock := m.templateLock(name)
		lock.Lock()
		// Read the template again: a create, possibly in another adf process, may have just used it.
		t, err := m.find(ctx, name)
		if err == nil && templateIdle(t, idle, now) {
			m.logf(ctx, "stopping the idle %s template (no new desktop for %s)", o.Name, idle)
			if err := m.RT.Stop(ctx, name); err != nil {
				m.logf(ctx, "could not stop the %s template: %v", o.Name, err)
			} else {
				stopped = append(stopped, o.Name)
			}
		}
		lock.Unlock()
	}
	return stopped, nil
}

// templateIdle reports whether t is a running template last used at least idle before now. A
// template with no usable adf.used label counts as idle. A machine at a template's name that is
// not a template (a desktop named template-ubuntu, made before such names were reserved) never is.
func templateIdle(t *smolvm.Machine, idle time.Duration, now time.Time) bool {
	if t == nil || t.State != "running" || t.Labels[LabelRole] != RoleTemplate {
		return false
	}
	used, err := strconv.ParseInt(t.Labels[LabelUsed], 10, 64)
	return err != nil || now.Sub(time.Unix(used, 0)) >= idle
}
```

- [ ] **Step 4: Add `Templates` to `Capacity` (`internal/fleet/fleet.go`)**

In the `Capacity` struct, after `MoreThatFit`, add:

```go
	Templates   []TemplateStatus `json:"templates"`
```

In the `Capacity` method, change `c := Capacity{Limits: m.Limits, MoreThatFit: -1}` to:

```go
	c := Capacity{Limits: m.Limits, MoreThatFit: -1, Templates: templatesIn(ms)}
```

Run `gofmt -w internal/fleet/fleet.go` to realign the struct tags.

- [ ] **Step 5: Run the fleet tests**

Run: `go test -race ./internal/fleet/`
Expected: PASS.

- [ ] **Step 6: Make the idle loop stop idle templates too (`cmd/adf/limits.go`)**

Replace `runIdlePauser` with:

```go
// runIdlePauser, once a minute until ctx is done, pauses idle desktops and stops templates
// other than the default that no create has used for idle. Pausing desktops needs the
// activity log (logPath) to know when they were last used; stopping templates does not.
func runIdlePauser(ctx context.Context, f *fleet.Manager, logPath string, idle time.Duration) {
	if idle <= 0 {
		return
	}
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if logPath != "" {
				last, _ := activity.LastActive(logPath)
				_, _ = f.PauseIdle(ctx, last, idle, time.Now())
			}
			_, _ = f.StopIdleTemplates(ctx, idle, time.Now())
		}
	}
}
```

- [ ] **Step 7: Run the loop even without an activity log**

In `cmd/adf/mcp.go`, replace:

```go
			if log := activityLog(); log != nil {
				opts.Activity = log // assigned only when non-nil, so the interface is never a typed nil
				go runIdlePauser(cmd.Context(), a.fleet, log.Path, idle)
			}
```

with:

```go
			logPath := ""
			if log := activityLog(); log != nil {
				opts.Activity = log // assigned only when non-nil, so the interface is never a typed nil
				logPath = log.Path
			}
			go runIdlePauser(cmd.Context(), a.fleet, logPath, idle)
```

In `cmd/adf/cua.go`, replace:

```go
			if log := activityLog(); log != nil {
				opts.Activity = log // assigned only when non-nil, so the interface is never a typed nil
				go runIdlePauser(ctx, a.fleet, log.Path, idle)
			}
```

with:

```go
			logPath := ""
			if log := activityLog(); log != nil {
				opts.Activity = log // assigned only when non-nil, so the interface is never a typed nil
				logPath = log.Path
			}
			go runIdlePauser(ctx, a.fleet, logPath, idle)
```

(`cmd/adf/console.go` already starts the loop unconditionally.)

- [ ] **Step 8: Run all tests**

Run: `gofmt -l internal cmd && go vet ./... && go test -race ./...`
Expected: no gofmt output; PASS.

- [ ] **Step 9: Commit**

```sh
git add internal/fleet/template.go internal/fleet/fleet.go internal/fleet/fleet_test.go cmd/adf/limits.go cmd/adf/mcp.go cmd/adf/cua.go
git commit -m "Report every template and stop idle templates other than Debian

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 10: CLI: --os, the OS column, adf os

**Files:**
- Modify: `cmd/adf/lifecycle.go`

- [ ] **Step 1: Add the imports and a help helper**

Add `"strings"` and `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` to the imports of `cmd/adf/lifecycle.go`, and add at the end of the file:

```go
// osFlagHelp is the help text of every --os flag.
func osFlagHelp() string {
	return "desktop environment: " + strings.Join(image.Names(), ", ") + " (adf os describes them)"
}
```

- [ ] **Step 2: Replace the `initCmd` definition**

```go
	var initOS string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Build and warm a desktop template (the first run takes a few minutes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			start := time.Now()
			if err := a.fleet.EnsureTemplate(cmd.Context(), initOS); err != nil {
				return err
			}
			if err := a.fleet.WarmTemplate(cmd.Context(), initOS); err != nil {
				return err
			}
			hint := "adf create NAME"
			if initOS != image.Default {
				hint += " --os " + initOS
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s template ready in %s; create desktops with '%s'\n",
				initOS, time.Since(start).Round(100*time.Millisecond), hint)
			return nil
		},
	}
	initCmd.Flags().StringVar(&initOS, "os", image.Default, osFlagHelp())
```

- [ ] **Step 3: Replace the `create` definition**

`create` now builds the template on first use, like the MCP server and the console do.

```go
	var createOS string
	create := &cobra.Command{
		Use:   "create NAME...",
		Short: "Create running desktops branched from a warm template",
		Example: `  adf create a b               # two Debian desktops with Firefox
  adf create shop --os ubuntu  # an Ubuntu desktop with Google Chrome`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			for _, name := range args {
				start := time.Now()
				err := a.record(name, "create_desktop", createOS, func() error {
					if err := fleet.ValidateNewName(name); err != nil {
						return err
					}
					if err := a.fleet.EnsureTemplate(cmd.Context(), createOS); err != nil {
						return err
					}
					_, err := a.fleet.CreateDesktop(cmd.Context(), name, createOS)
					return err
				})
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "created %s (%s) in %s\n", name, createOS, time.Since(start).Round(10*time.Millisecond))
			}
			return nil
		},
	}
	create.Flags().StringVar(&createOS, "os", image.Default, osFlagHelp())
```

- [ ] **Step 4: Add the OS column to `ls`**

Replace the two table lines in `ls` with:

```go
			fmt.Fprintln(w, "NAME\tSTATE\tOS")
			for _, d := range ds {
				fmt.Fprintf(w, "%s\t%s\t%s\n", d.Name, d.State, d.OS)
			}
```

- [ ] **Step 5: List templates in `status`**

In `status`, right after the `fmt.Fprintf(out, "Desktops: ...` line, add:

```go
			parts := make([]string, 0, len(c.Templates))
			for _, t := range c.Templates {
				parts = append(parts, t.OS+" "+t.State)
			}
			fmt.Fprintf(out, "Templates: %s\n", strings.Join(parts, ", "))
```

and right before the final `return nil` of `status`, add:

```go
			if idle, err := idleFromEnv(); err == nil && idle > 0 {
				fmt.Fprintf(out, "Templates other than %s stop after %s without a new desktop\n", image.Default, humanDuration(idle))
			}
```

- [ ] **Step 6: Add the `os` command**

Before the final `return` of `lifecycleCommands`, add:

```go
	osCmd := &cobra.Command{
		Use:   "os",
		Short: "List the desktop environments adf can create (choose one with --os)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			ts, err := a.fleet.Templates(cmd.Context())
			if err != nil {
				return err
			}
			state := map[string]string{}
			for _, t := range ts {
				state[t.OS] = t.State
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "OS\tDESKTOP\tTEMPLATE")
			for _, o := range image.Catalog {
				name := o.Name
				if name == image.Default {
					name += " (default)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", name, o.Summary, state[o.Name])
			}
			return w.Flush()
		},
	}
```

and change the return to:

```go
	return []*cobra.Command{doctor, initCmd, status, osCmd, create, ls, start, pause, stop, rm}
```

- [ ] **Step 7: Build and try it**

```sh
go vet ./cmd/adf/ && go build -o bin/adf ./cmd/adf
bin/adf os
bin/adf create x --os windows; echo "exit $?"
bin/adf ls
bin/adf status
```

Expected:
- `bin/adf os` prints a table with `debian (default)` (template `running`) and `ubuntu` (template `missing`: Task 1's VM had a different name and was deleted).
- `create x --os windows` prints `adf: unknown OS "windows": choose one of debian, ubuntu` and `exit 1`.
- `ls` has the `OS` column.
- `status` has a `Templates: debian running, ubuntu missing` line.

- [ ] **Step 8: Run all tests and commit**

Run: `go test ./...`
Expected: PASS.

```sh
git add cmd/adf/lifecycle.go
git commit -m "Choose the OS from the CLI and list the catalog with adf os

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 11: MCP: os on create_desktop

**Files:**
- Modify: `internal/mcpserver/lifecycle.go`, `internal/mcpserver/server.go`, `internal/mcpserver/record.go`
- Modify: `internal/mcpserver/server_test.go`
- Modify: `go.mod`, `go.sum` (jsonschema-go becomes a direct dependency)

- [ ] **Step 1: Write the failing tests: append to `internal/mcpserver/server_test.go`**

```go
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
	if _, ok := rt.Machines["adf-w"]; ok {
		t.Fatal("no desktop may be created for an unknown OS")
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
```

In `TestFleetStatus`, add to the condition: `|| !strings.Contains(text(res), `"templates":[{"os":"debian","state":"running"},{"os":"ubuntu","state":"missing"}]`)`.

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/mcpserver/`
Expected: FAIL (`TestCreateUbuntuDesktop`: the desktop is Debian; schema has no enum). `TestFleetStatus` passes already (Task 9).

- [ ] **Step 3: Edit `internal/mcpserver/lifecycle.go`**

a) Replace `desktopInfo` and add `createIn` and helpers:

```go
type desktopInfo struct {
	Name  string `json:"name"`
	State string `json:"state"`
	OS    string `json:"os"`
}

type createIn struct {
	Name string `json:"name" jsonschema:"desktop name: 1 to 40 lowercase letters, digits or dashes"`
	OS   string `json:"os,omitempty" jsonschema:"desktop environment: operating system, desktop and browser"`
}

// createSchema is create_desktop's input schema: the inferred one, with os limited to the catalog.
func createSchema() *jsonschema.Schema {
	s, err := jsonschema.For[createIn](nil)
	if err != nil {
		panic(err) // createIn is fixed at compile time, so this cannot fail at run time
	}
	names := make([]any, 0, len(image.Catalog))
	for _, n := range image.Names() {
		names = append(names, n)
	}
	s.Properties["os"].Enum = names
	s.Properties["os"].Default = json.RawMessage(strconv.Quote(image.Default))
	return s
}

// catalogText lists the desktop environments for descriptions, such as
// "debian (Debian 13 with openbox and Firefox ESR, the default), ubuntu (...)".
func catalogText() string {
	parts := make([]string, 0, len(image.Catalog))
	for _, o := range image.Catalog {
		p := o.Name + " (" + o.Summary
		if o.Name == image.Default {
			p += ", the default"
		}
		parts = append(parts, p+")")
	}
	return strings.Join(parts, ", ")
}
```

b) Replace the `create_desktop` registration with:

```go
	mcp.AddTool(s, &mcp.Tool{
		Name: "create_desktop",
		Description: "Create a new running desktop and return a screenshot of it. Each desktop is an isolated microVM. " +
			"Choose its environment with os: " + catalogText() + ". The first desktop of each os on a machine builds " +
			"its template, which takes one to two minutes; later calls take about a second.",
		InputSchema: createSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)},
	}, recorded(t, "create_desktop", createName, createDetail, t.createDesktop))
```

c) In `listDesktops`, the append becomes `desktopInfo{Name: d.Name, State: d.State, OS: d.OS}`.

d) Replace `createDesktop` with:

```go
func (t *tools) createDesktop(ctx context.Context, req *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, any, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	start := time.Now()
	if err := t.ensureTemplate(ctx, in.OS); err != nil {
		return nil, nil, err
	}
	d, err := t.fleet.CreateDesktop(ctx, in.Name, in.OS)
	if err != nil {
		return nil, nil, err
	}
	note := fmt.Sprintf("created desktop %q (%s) in %s", in.Name, d.OS, time.Since(start).Round(10*time.Millisecond))
	return t.withScreenshot(ctx, in.Name, nil, 0, note)
}
```

e) Imports of `lifecycle.go` become:

```go
import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
)
```

- [ ] **Step 4: Add the record helpers to `internal/mcpserver/record.go`, after `nameOf`**

```go
func createName(in createIn) string { return in.Name }

// createDetail records the desktop's catalog entry.
func createDetail(in createIn) string {
	if in.OS == "" {
		return image.Default
	}
	return in.OS
}
```

Add `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` to `record.go`'s imports.

- [ ] **Step 5: Ensure templates per entry in `internal/mcpserver/server.go`**

a) In `tools`, replace `ensured bool // template provisioned during this process's lifetime` with:

```go
	ensured map[string]bool // templates provisioned during this process's lifetime, by catalog entry
```

b) In `New`, change `t := &tools{fleet: f, opts: opts}` to `t := &tools{fleet: f, opts: opts, ensured: map[string]bool{}}`.

c) Replace `ensureTemplate` with:

```go
// ensureTemplate provisions a catalog entry's template once per process; later calls are free.
// t.mu guards only the ensured map: the fleet serializes work on each template, so a slow first
// build of one OS must not hold up creates of another.
func (t *tools) ensureTemplate(ctx context.Context, osName string) error {
	t.mu.Lock()
	done := t.ensured[osName]
	t.mu.Unlock()
	if done {
		return nil
	}
	if err := t.fleet.EnsureTemplate(ctx, osName); err != nil {
		return err
	}
	t.mu.Lock()
	t.ensured[osName] = true
	t.mu.Unlock()
	return nil
}
```

d) In `instructions()`, change the first format line from `"Sandboxed Linux desktops (%dx%d, Firefox) for computer use. Each desktop is an isolated "+` to:

```go
	return fmt.Sprintf("Sandboxed Linux desktops (%dx%d) for computer use, in these environments (create_desktop's os): %s. Each desktop is an isolated "+
```

and its final arguments from `image.Width, image.Height)` to `image.Width, image.Height, catalogText())`.

- [ ] **Step 6: Tidy modules and run the tests**

Run: `go mod tidy && go vet ./... && go test -race ./internal/mcpserver/ ./...`
Expected: `go.mod` now lists `github.com/google/jsonschema-go` in the main `require` block; PASS.

- [ ] **Step 7: Commit**

```sh
git add internal/mcpserver/lifecycle.go internal/mcpserver/server.go internal/mcpserver/record.go internal/mcpserver/server_test.go go.mod go.sum
git commit -m "Let agents choose the OS in create_desktop and see it in list_desktops

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 12: Console: OS in the API, picker and badge

**Files:**
- Modify: `internal/console/console.go`
- Modify: `internal/console/console_test.go`
- Modify: `internal/console/web/index.html`, `internal/console/web/app.js`, `internal/console/web/style.css`

- [ ] **Step 1: Write the failing tests in `internal/console/console_test.go`**

Replace `TestStatus` with:

```go
func TestStatus(t *testing.T) {
	_, ts := newServer(t, newRuntime(), Options{})
	var out struct {
		Template  string
		Templates []struct{ OS, State string }
		Catalog   []struct{ Name, Summary string }
	}
	decode(t, do(t, ts, "GET", "/api/status", "", true), &out)
	if out.Template != "running" {
		t.Fatalf("template = %q", out.Template)
	}
	if len(out.Templates) != 2 || out.Templates[0].OS != "debian" || out.Templates[0].State != "running" ||
		out.Templates[1].OS != "ubuntu" || out.Templates[1].State != "missing" {
		t.Fatalf("templates = %+v", out.Templates)
	}
	if len(out.Catalog) != 2 || out.Catalog[0].Name != "debian" || out.Catalog[1].Name != "ubuntu" || out.Catalog[1].Summary == "" {
		t.Fatalf("catalog = %+v", out.Catalog)
	}
}
```

Append:

```go
func TestCreateDesktopWithOS(t *testing.T) {
	rt := newRuntime()
	tpl := fleet.TemplateFor("ubuntu")
	rt.Machines[tpl] = &smolvm.Machine{Name: tpl, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelOS: "ubuntu"}}
	next := rt.ExecFunc
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		if name == tpl && argv[0] == "cat" {
			return []byte(image.Ubuntu.Version), nil
		}
		return next(name, stdin, argv)
	}
	rec := &memRecorder{}
	_, ts := newServer(t, rt, Options{Recorder: rec})
	if res := do(t, ts, "POST", "/api/desktops", `{"name":"u","os":"ubuntu"}`, true); res.StatusCode != http.StatusCreated {
		t.Fatalf("status = %d", res.StatusCode)
	}
	if m := rt.Machines["adf-u"]; m == nil || m.Labels[fleet.LabelOS] != "ubuntu" {
		t.Fatalf("machine = %+v", m)
	}
	if ev := rec.all(); len(ev) != 1 || ev[0].Detail != "ubuntu" {
		t.Fatalf("events = %+v", ev)
	}
	var list struct{ Desktops []struct{ Name, OS string } }
	decode(t, do(t, ts, "GET", "/api/desktops", "", true), &list)
	got := map[string]string{}
	for _, d := range list.Desktops {
		got[d.Name] = d.OS
	}
	if got["a"] != "debian" || got["u"] != "ubuntu" {
		t.Fatalf("OS by desktop = %v", got)
	}
	if res := do(t, ts, "POST", "/api/desktops", `{"name":"w","os":"windows"}`, true); res.StatusCode != http.StatusBadRequest {
		t.Fatalf("unknown os: status = %d", res.StatusCode)
	}
}
```

- [ ] **Step 2: Run the tests to see them fail**

Run: `go test ./internal/console/`
Expected: FAIL (`TestStatus`: no templates or catalog; `TestCreateDesktopWithOS`: desktop is Debian, unknown os gives 500).

- [ ] **Step 3: Edit `internal/console/console.go`**

a) Add `OS` to `desktopJSON`:

```go
type desktopJSON struct {
	Name  string        `json:"name"`
	State string        `json:"state"`
	OS    string        `json:"os"`
	Stats *desktopStats `json:"stats,omitempty"`
}
```

b) In `handleList`, `j := desktopJSON{Name: d.Name, State: d.State}` becomes `j := desktopJSON{Name: d.Name, State: d.State, OS: d.OS}`.

c) In `handleStatus`, build the catalog and add two keys. Before `writeJSON`:

```go
	catalog := make([]map[string]string, 0, len(image.Catalog))
	for _, o := range image.Catalog {
		catalog = append(catalog, map[string]string{"name": o.Name, "summary": o.Summary})
	}
```

and add to the map:

```go
		"templates":          capacity.Templates,
		"catalog":            catalog,
```

d) Replace `handleCreate` with:

```go
func (s *Server) handleCreate(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		OS   string `json:"os"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&body); err != nil {
		writeMessage(w, http.StatusBadRequest, `send JSON like {"name": "agent-1", "os": "debian"}`)
		return
	}
	if err := fleet.ValidateNewName(body.Name); err != nil {
		writeErr(w, err)
		return
	}
	detail := body.OS
	if detail == "" {
		detail = image.Default
	}
	start := time.Now()
	err := s.fleet.EnsureTemplate(r.Context(), body.OS)
	if err == nil {
		_, err = s.fleet.CreateDesktop(r.Context(), body.Name, body.OS)
	}
	s.record(body.Name, "create_desktop", detail, start, err)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"name": body.Name})
}
```

e) In `writeErr`, the first case becomes:

```go
	case errors.Is(err, computer.ErrInvalid), errors.Is(err, fleet.ErrInvalidName), errors.Is(err, fleet.ErrUnknownOS):
```

f) Add `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` to the imports.

- [ ] **Step 4: Run the Go tests**

Run: `go vet ./internal/console/ && go test -race ./internal/console/`
Expected: PASS.

- [ ] **Step 5: Add the picker and badge to `internal/console/web/index.html`**

In the create form, between the `<input id="create-name" .../>` element and the button, add:

```html
    <label for="create-os" class="visually-hidden">Desktop environment</label>
    <select id="create-os" hidden></select>
```

In the tile template, right after `<a class="name"></a>`, add:

```html
      <span class="os-badge" hidden></span>
```

- [ ] **Step 6: Wire them up in `internal/console/web/app.js`**

a) After the `$("template-note").textContent = { ... }[s.template] || ...;` statement in `renderRoom`, add:

```js
  renderOSPicker(s);
```

b) Add this function right after `renderRoom`:

```js
// The OS picker lists the catalog the server reports. It is filled once, and only shown when
// there is more than one entry.
function renderOSPicker(s) {
  const select = $("create-os");
  if (select.options.length || !s.catalog) return;
  for (const o of s.catalog) {
    const opt = el("option", "", o.name);
    opt.value = o.name;
    opt.title = o.summary;
    select.append(opt);
  }
  select.hidden = s.catalog.length < 2;
}
```

c) In the create-form submit handler, replace:

```js
  if (state.status && state.status.template !== "running") {
    toast(`Creating ${name}. The first desktop builds the template, which takes a minute or two.`);
  }
  try {
    await api("/api/desktops", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name }) });
```

with:

```js
  const os = $("create-os").value || undefined;
  const tpl = ((state.status && state.status.templates) || []).find((t) => t.os === os);
  if (tpl && tpl.state === "missing") {
    toast(`Creating ${name}. The first ${os} desktop builds its template, which takes a minute or two.`);
  } else if (tpl && tpl.state !== "running") {
    toast(`Creating ${name}. The ${os} template starts first, which takes a few seconds.`);
  }
  try {
    await api("/api/desktops", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ name, os }) });
```

d) In `updateTile`, after `node.querySelector(".state-text").textContent = c.text;`, add:

```js
  const badge = node.querySelector(".os-badge");
  badge.textContent = d.os || "";
  badge.hidden = !d.os;
```

- [ ] **Step 7: Style them in `internal/console/web/style.css`**

Change the three `input` rules to cover `select` too:

```css
input, select {
```

```css
input:hover, select:hover { border-color: var(--line-strong); }
input:focus-visible, select:focus-visible { outline: none; border-color: var(--text); }
```

After the `.umd .state-text` rule, add:

```css
.umd .os-badge { flex: none; padding: 1px 8px; border: 1px solid var(--line); border-radius: 999px; color: var(--muted); font-size: 12.5px; font-weight: 500; }
```

- [ ] **Step 8: Check the page**

```sh
node --check internal/console/web/app.js
go build -o bin/adf ./cmd/adf
bin/adf console --no-open &
```

Open the printed URL with the adf desktop tools or a local browser. Expected: the header shows the name box, an OS picker with `debian` and `ubuntu`, and "New desktop"; existing desktop tiles show a `debian` badge next to the name. Stop the console with `kill %1`.

- [ ] **Step 9: Commit**

```sh
git add internal/console/console.go internal/console/console_test.go internal/console/web/index.html internal/console/web/app.js internal/console/web/style.css
git commit -m "Pick the OS of a new desktop in the console and show each desktop's OS

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 13: cua-server: map Cua's os to a catalog entry

**Files:**
- Modify: `internal/cuaserver/vms.go`, `internal/cuaserver/server.go`
- Modify: `internal/cuaserver/vms_test.go`

- [ ] **Step 1: Write the failing test: append to `internal/cuaserver/vms_test.go`**

```go
func TestCreateVMChoosesTheOS(t *testing.T) {
	rt := newRuntime()
	tpl := fleet.TemplateFor("ubuntu")
	rt.Machines[tpl] = &smolvm.Machine{Name: tpl, State: "running", Branchable: true,
		Labels: map[string]string{fleet.LabelRole: fleet.RoleTemplate, fleet.LabelOS: "ubuntu"}}
	next := rt.ExecFunc
	rt.ExecFunc = func(name, stdin string, argv []string) ([]byte, error) {
		if name == tpl && argv[0] == "cat" {
			return []byte(image.Ubuntu.Version), nil
		}
		return next(name, stdin, argv)
	}
	ts, rec := newServer(t, rt, Options{})
	for body, want := range map[string]string{
		`{"name":"cua-l","os":"Linux"}`:  "debian",
		`{"name":"cua-u","os":"ubuntu"}`: "ubuntu",
		`{"name":"cua-n"}`:               "debian",
	} {
		res, out := request(t, ts, "POST", "/v1/vms", bearer, body)
		if res.StatusCode != http.StatusOK {
			t.Fatalf("%s: %d %s", body, res.StatusCode, out)
		}
		v := decodeVM(t, out)
		if got := rt.Machines[fleet.DesktopPrefix+v.Name].Labels[fleet.LabelOS]; got != want || v.OS != "linux" {
			t.Fatalf("%s: adf.os = %q, VM os = %q; want %q and linux", body, got, v.OS, want)
		}
	}
	for _, e := range rec.all() {
		if e.Action == "create_desktop" && e.Desktop == "cua-u" && e.Detail != "ubuntu" {
			t.Fatalf("create event detail = %q, want ubuntu", e.Detail)
		}
	}
}
```

Add `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` and `"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"` to the test file's imports.

- [ ] **Step 2: Run it to see it fail**

Run: `go test ./internal/cuaserver/ -run TestCreateVMChoosesTheOS`
Expected: FAIL (`{"os":"ubuntu"}` gets 400 "adf desktops run Linux").

- [ ] **Step 3: Edit `internal/cuaserver/vms.go`**

a) In `handleCreateVM`, replace everything from `if body.OS != "" && !strings.EqualFold(body.OS, "linux") {` to the end of the function with:

```go
	osName, err := cuaOS(body.OS)
	if err != nil {
		writeDetail(w, http.StatusBadRequest, err.Error())
		return
	}
	start := time.Now()
	name, err := s.createDesktop(r, body.Name, osName)
	s.record(name, "create_desktop", osName, start, err == nil, errText(err))
	if err != nil {
		writeFleetErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, toVM(r, fleet.Desktop{Name: name, State: "running", OS: osName}))
}

// cuaOS maps the os of a Cua create request to an adf catalog entry. Cua names OS families
// ("linux", "windows", "macos"); adf also accepts its own entry names, such as "ubuntu".
func cuaOS(requested string) (string, error) {
	r := strings.ToLower(requested)
	if r == "" || r == "linux" {
		return image.Default, nil
	}
	if _, ok := image.Lookup(r); ok {
		return r, nil
	}
	return "", fmt.Errorf("adf desktops run Linux; os %q is not available (use linux, or one of %s)", requested, strings.Join(image.Names(), ", "))
}
```

b) Replace `createDesktop` with:

```go
func (s *Server) createDesktop(r *http.Request, name, osName string) (string, error) {
	ctx, cancel := detached(r.Context())
	defer cancel()
	if err := s.ensureTemplate(ctx, osName); err != nil {
		return name, err
	}
	if name != "" {
		_, err := s.fleet.CreateDesktop(ctx, name, osName)
		return name, err
	}
	for range 3 { // a fresh random name is very unlikely to be taken, but retry if it is
		name = s.opts.NamePrefix + randomSuffix()
		_, err := s.fleet.CreateDesktop(ctx, name, osName)
		if !errors.Is(err, fleet.ErrExists) {
			return name, err
		}
	}
	return name, fmt.Errorf("could not find a free desktop name starting with %q", s.opts.NamePrefix)
}
```

c) Add `"github.com/CodeGeek04/agent-desktop-fleet/internal/image"` to the imports.

- [ ] **Step 4: Ensure templates per entry in `internal/cuaserver/server.go`**

a) In `Server`, replace the two `ensure` fields with:

```go
	ensureMu sync.Mutex      // guards ensured
	ensured  map[string]bool // templates provisioned during this process's lifetime, by catalog entry
```

b) In `New`, add `ensured: map[string]bool{},` to the `&Server{...}` literal.

c) Replace `ensureTemplate` with:

```go
// ensureTemplate provisions a catalog entry's template once per process; later calls are free.
// ensureMu guards only the ensured map: the fleet serializes work on each template, so a slow
// first build of one OS must not hold up creates of another.
func (s *Server) ensureTemplate(ctx context.Context, osName string) error {
	s.ensureMu.Lock()
	done := s.ensured[osName]
	s.ensureMu.Unlock()
	if done {
		return nil
	}
	if err := s.fleet.EnsureTemplate(ctx, osName); err != nil {
		return err
	}
	s.ensureMu.Lock()
	s.ensured[osName] = true
	s.ensureMu.Unlock()
	return nil
}
```

- [ ] **Step 5: Run the tests**

Run: `go vet ./internal/cuaserver/ && go test -race ./internal/cuaserver/`
Expected: PASS, including the existing `{"os":"windows"}` case (400, "adf desktops run Linux").

- [ ] **Step 6: Commit**

```sh
git add internal/cuaserver/vms.go internal/cuaserver/server.go internal/cuaserver/vms_test.go
git commit -m "Map the os of Cua create requests to a catalog entry

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 14: End-to-end on real smolvm, and measurements

**Files:**
- Create: `tests/integration/ubuntu_test.go`

- [ ] **Step 1: Write `tests/integration/ubuntu_test.go`**

```go
//go:build integration

package integration

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// TestUbuntuDesktop builds the Ubuntu template from ubuntu:26.04 (Setup and Finish, so Chrome
// is installed here) unless it exists, then checks an Ubuntu desktop next to a Debian one.
func TestUbuntuDesktop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Minute)
	defer cancel()
	m := fleet.NewManager(smolvm.New(smolvmBin(t), runner.Exec{}), os.Stderr)
	names := []string{"it-u", "it-u2", "it-u3", "it-d"}
	for _, n := range names {
		_ = m.Delete(ctx, n) // leftovers from an earlier failed run
		t.Cleanup(func() { _ = m.Delete(context.Background(), n) })
	}

	begin := time.Now()
	if err := m.EnsureTemplate(ctx, "ubuntu"); err != nil {
		t.Fatal(err)
	}
	t.Logf("ubuntu template ready in %s", time.Since(begin))
	begin = time.Now()
	if _, err := m.CreateDesktop(ctx, "it-u", "ubuntu"); err != nil {
		t.Fatal(err)
	}
	t.Logf("created ubuntu desktop in %s", time.Since(begin))
	if err := m.EnsureTemplate(ctx, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := m.CreateDesktop(ctx, "it-d", ""); err != nil {
		t.Fatal(err)
	}

	ds, err := m.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	osOf := map[string]string{}
	for _, d := range ds {
		osOf[d.Name] = d.OS
	}
	if osOf["it-u"] != "ubuntu" || osOf["it-d"] != "debian" {
		t.Fatalf("OS by desktop = %v", osOf)
	}

	// Chrome is up, runs as adf (so its sandbox works), and takes typing.
	if _, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "search", "--onlyvisible", "--class", "google-chrome"); err != nil {
		t.Fatalf("no Chrome window: %v", err)
	}
	if out, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "getactivewindow", "getwindowname"); err != nil || !strings.Contains(string(out), "Google Chrome") {
		t.Fatalf("Chrome does not have the keyboard: active window %q, err %v", out, err)
	}
	out, err := m.Exec(ctx, "it-u", "ps", "-o", "user=", "-C", "chrome")
	if err != nil || strings.TrimSpace(string(out)) == "" {
		t.Fatalf("ps: %v %q", err, out)
	}
	for _, user := range strings.Fields(string(out)) {
		if user != "adf" {
			t.Fatalf("a chrome process runs as %q, want adf", user)
		}
	}
	c := m.Computer("it-u")
	if err := c.Key(ctx, "ctrl+l"); err != nil {
		t.Fatal(err)
	}
	if err := c.Type(ctx, "adf ubuntu check"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(2 * time.Second) // let Chrome paint the typed text before the screenshot
	png, err := c.Screenshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	shot := filepath.Join(os.TempDir(), "adf-ubuntu-check.png")
	if err := os.WriteFile(shot, png, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("screenshot for a person to check (typed text in the address bar, no warning bars): %s", shot)

	// Pause and resume.
	if err := m.Pause(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}

	// Stop and start. The desktop has another hostname than the template its Chrome profile came
	// from, so this checks that Chrome's stale profile lock does not keep it from starting.
	if err := m.Stop(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, "it-u"); err != nil {
		t.Fatalf("Chrome did not come back after a stop and start: %v", err)
	}
	if out, err := m.Exec(ctx, "it-u", "env", "DISPLAY=:1", "xdotool", "getactivewindow", "getwindowname"); err != nil || !strings.Contains(string(out), "Google Chrome") {
		t.Fatalf("after a restart Chrome does not have the keyboard: active window %q, err %v", out, err)
	}

	// Save, delete and restore keep the OS.
	path := filepath.Join(t.TempDir(), "it-u.checkpoint")
	if err := m.Save(ctx, "it-u", path, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, "it-u"); err != nil {
		t.Fatal(err)
	}
	d, err := m.Restore(ctx, path, "it-u")
	if err != nil {
		t.Fatal(err)
	}
	if d.OS != "ubuntu" {
		t.Fatalf("restored desktop OS = %q, want ubuntu", d.OS)
	}

	// An idle Ubuntu template stops; its desktops keep running; the next create starts it again.
	if _, err := m.CreateDesktop(ctx, "it-u2", "ubuntu"); err != nil {
		t.Fatal(err)
	}
	stopped, err := m.StopIdleTemplates(ctx, time.Minute, time.Now().Add(time.Hour))
	if err != nil || len(stopped) != 1 || stopped[0] != "ubuntu" {
		t.Fatalf("stopped = %q, err = %v", stopped, err)
	}
	if _, err := m.Computer("it-u2").Screenshot(ctx); err != nil {
		t.Fatalf("a desktop must keep running after its template stops: %v", err)
	}
	begin = time.Now()
	if _, err := m.CreateDesktop(ctx, "it-u3", "ubuntu"); err != nil {
		t.Fatal(err)
	}
	t.Logf("created an ubuntu desktop from a stopped template in %s", time.Since(begin))
}
```

- [ ] **Step 2: Run the whole integration suite**

Run: `go test -tags integration -timeout 40m ./tests/integration/ -v 2>&1 | tail -60`
Expected: `TestConsoleEndToEnd`, `TestFleetEndToEnd`, `TestPauseSaveAndRestore`, `TestMCPOverStdio` and `TestUbuntuDesktop` PASS. Note the logged times (template build, create, create from a stopped template). Open the logged screenshot (Read tool): Chrome shows "adf ubuntu check" in the address bar, with no warning, sign-in or first-run bars.

- [ ] **Step 3: Measure idle memory per desktop**

```sh
go build -o bin/adf ./cmd/adf
bin/adf create m-deb && bin/adf create m-ubu --os ubuntu
sleep 60
for n in m-deb m-ubu; do
  pid=$(smolvm machine ls --json | python3 -c "import json,sys; print([m['pid'] for m in json.load(sys.stdin) if m['name']=='adf-$n'][0])")
  echo "$n $(( $(ps -o rss= -p "$pid") / 1024 )) MB"
done
bin/adf rm m-deb m-ubu
```

Note both numbers for the README (Task 15).

- [ ] **Step 4: Commit**

```sh
git add tests/integration/ubuntu_test.go
git commit -m "Test Ubuntu desktops end to end on real smolvm

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 15: Docs

**Files:**
- Modify: `README.md`
- Modify: `skills/adf-desktops/SKILL.md`, then copy it to `plugin/skills/adf-desktops/SKILL.md`

- [ ] **Step 1: README intro**

Replace the paragraph that starts `Each desktop is a [smolvm](https://github.com/smol-machines/smolvm) microVM running Xvfb, openbox` with:

```markdown
Each desktop is a [smolvm](https://github.com/smol-machines/smolvm) microVM with a 1280x800
screen and a browser: Debian with openbox and Firefox (the default), or Ubuntu with Xfce and
Google Chrome. Desktops are copies of a running template, so they start in about a second and
share its memory until they change it.
```

- [ ] **Step 2: README quick start**

In the Quick start code block, after the `adf create a b` line, add:

```sh
adf create shop --os ubuntu   # Ubuntu with Google Chrome; adf os lists the choices
```

- [ ] **Step 3: New README section, right before `## Use with your coding agent`**

Fill in the measured numbers from Task 14 Steps 2 and 3 where the text says MEASURED.

```markdown
## Choose the OS

| `--os` | Desktop | Browser |
|---|---|---|
| `debian` (default) | Debian 13, openbox | Firefox ESR |
| `ubuntu` | Ubuntu 26.04, Xfce | Google Chrome |

`adf os` lists them with the state of each template. Pass `--os` to `adf create` and `adf init`,
`os` to the MCP tool `create_desktop`, or pick it in the console.

- Each OS has its own template. The first desktop of an OS builds it, which takes a few minutes
  (MEASURED for Ubuntu on an Apple silicon Mac). adf installs Google Chrome on your computer while
  it builds the Ubuntu template, because Chrome may not be redistributed in a published image.
- The Debian template stays running. Other templates stop after `ADF_IDLE_PAUSE` without a new
  desktop; their desktops keep running, and the next new desktop starts the template again in a
  few seconds.
- An idle Debian desktop uses about MEASURED MB of memory and an idle Ubuntu desktop about
  MEASURED MB.
- Chrome runs as the user `adf` and saves downloads to `/home/adf/Downloads`; Firefox on Debian
  saves them to `/root/Downloads`.
- Save and restore keep a desktop's OS.
- After upgrading adf, restart running `adf mcp`, `adf console` and `adf cua-server` processes:
  older ones wait for a Firefox window when they wake a stopped Ubuntu desktop.
```

- [ ] **Step 4: README Cua section**

Replace `and regions in create requests are ignored: every desktop is 1280x800 with Firefox.` with:

```markdown
and regions in create requests are ignored: every desktop is 1280x800. `os` may be `linux`
(Debian) or an adf OS such as `ubuntu`. Run `adf init --os ubuntu` before the first Ubuntu
create: building a template takes longer than Cua clients wait for a new VM.
```

- [ ] **Step 5: README variables table**

Replace the `ADF_IDLE_PAUSE` and `ADF_IMAGE` rows with:

```markdown
| `ADF_IDLE_PAUSE` | 10m | pause desktops idle this long, and stop templates other than Debian unused this long; `0` turns both off |
| `ADF_IMAGE` | prebuilt | `build` builds the Debian template from `debian:trixie-slim`; a URL or file uses that image |
| `ADF_IMAGE_UBUNTU` | prebuilt | the same for the Ubuntu template (`build` uses `ubuntu:26.04`) |
```

- [ ] **Step 6: README releases paragraph**

In the Build from source section, replace:

```markdown
Releases: push a `vX.Y.Z` tag to build archives, publish them and update `Formula/adf.rb`. Push an
`image-vN` tag (matching `image.Version`) to publish the prebuilt desktop image.
```

with:

```markdown
Releases: push a `vX.Y.Z` tag to build archives, publish them and update `Formula/adf.rb`. Push an
`image-vN` tag (matching `image.Debian.Version`) to publish the prebuilt Debian desktop image, or
`image-NAME-vN` (such as `image-ubuntu-v1`, matching `image.Ubuntu.Version`) for another OS.
```

- [ ] **Step 7: The skill**

In `skills/adf-desktops/SKILL.md`, replace the sentence `adf gives you sandboxed Linux desktops (1280x800, Firefox, Debian) through its MCP tools.` with:

```markdown
adf gives you sandboxed Linux desktops (1280x800) through its MCP tools: Debian with Firefox by default, or Ubuntu with Google Chrome (`create_desktop` with `os: "ubuntu"`, for example when a site needs Chrome). Chrome on Ubuntu saves downloads to `/home/adf/Downloads`, Firefox on Debian to `/root/Downloads`.
```

Then copy it and run the test that keeps the copies equal:

```sh
cp skills/adf-desktops/SKILL.md plugin/skills/adf-desktops/SKILL.md
go test ./skills/
grep -rn -i "firefox" README.md skills plugin .claude-plugin internal/mcpserver | grep -v -i "debian\|firefox esr\|/root/Downloads"
```

Expected: the skills test passes, and the last `grep` prints nothing that still claims every desktop has Firefox.

- [ ] **Step 8: Commit**

```sh
git add README.md skills/adf-desktops/SKILL.md plugin/skills/adf-desktops/SKILL.md
git commit -m "Document choosing the OS of a desktop

Co-Authored-By: Claude Opus 5.5 <noreply@anthropic.com>"
```

---

### Task 16: Final checks, then PR and release with the user's go-ahead

- [ ] **Step 1: Full verification**

```sh
gofmt -l $(git ls-files '*.go')
go vet ./... && go vet -tags integration ./...
GOOS=linux GOARCH=amd64 go vet ./... && GOOS=windows GOARCH=amd64 go vet ./...
go test -race ./...
node --check internal/console/web/app.js
for p in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64; do GOOS=${p%/*} GOARCH=${p#*/} go build -o /dev/null ./cmd/adf || echo "FAIL $p"; done
git diff main --stat
git diff main | perl -CSD -ne 'print "$.: $_" if /\x{2014}/' | grep . || echo "no em dashes"
```

Expected: no gofmt output, vet and tests PASS, no `FAIL` lines, and `no em dashes`.

- [ ] **Step 2: Ask the user** whether to push the branch and open the PR. Do not push without a yes.

- [ ] **Step 3: With a yes, push and open the PR**

```sh
git push -u origin os-catalog
gh pr create --title "Choose the OS of each desktop: Ubuntu with Google Chrome next to Debian" --body "$(cat <<'EOF'
## Summary
- Adds an OS catalog (internal/image): Debian with Firefox stays the default; Ubuntu 26.04 with Xfce and Google Chrome is new.
- One template per OS; Chrome is installed on the user's computer while the Ubuntu template is built, never in the published image.
- --os on adf create and adf init, an OS column in adf ls, adf os, os on the MCP create_desktop tool, an OS picker and badge in the console, and os mapping in cua-server.
- Save and restore keep the OS (read from /etc/adf-os, because checkpoints drop labels).
- Templates other than Debian stop after ADF_IDLE_PAUSE; their desktops keep running.
- image.yml builds whichever entry a tag names (image-vN or image-ubuntu-vN).

Spec: docs/superpowers/specs/2026-12-18-os-catalog-design.md
Plan: docs/superpowers/plans/2026-12-18-os-catalog.md

## Test plan
- [x] go test -race ./...
- [x] go test -tags integration ./tests/integration/ on macOS (Apple silicon), including TestUbuntuDesktop
- [x] Chrome sandbox, first-run and panel checks by screenshot
- [ ] After merge: push image-ubuntu-v1 and check the image workflow publishes both architectures

🤖 Generated with [Claude Code](https://claude.com/claude-code)
EOF
)"
```

- [ ] **Step 4: After the PR merges, ask the user before each tag**

1. Pull main, push `image-ubuntu-v1`, and watch the image workflow (`gh run watch`). Check the release has `adf-desktop-ubuntu-v1-linux-amd64.tar.gz`, `adf-desktop-ubuntu-v1-linux-arm64.tar.gz` and their `.sha256` files.
2. Delete the local `adf-template-ubuntu` (`smolvm machine delete --name adf-template-ubuntu --force`), run `bin/adf init --os ubuntu` built from main, and note the time with the prebuilt image. Update the README number if it differs a lot.
3. Push `v0.2.0` and watch the release workflow, then upgrade the local adf with `install.sh` and run `adf doctor` and `adf os`.
