// Package image holds the guest desktop definition: provisioning scripts and display constants.
package image

import _ "embed"

// Version is written to /etc/adf-image-version once a template is provisioned.
// Bump it whenever desktop-setup.sh or desktop-start.sh changes.
const Version = "4"

// Display is the X display the desktop runs on.
const Display = ":1"

// Screen size. 1280x800 stays within current computer-use models' screenshot limits.
const (
	Width  = 1280
	Height = 800
)

// SetupScript installs the desktop packages. It runs once per template.
//
//go:embed desktop-setup.sh
var SetupScript string

// StartScript is installed as /usr/local/bin/desktop-start in the guest.
//
//go:embed desktop-start.sh
var StartScript string

// ResetBrowserScript stops Firefox and deletes its profile so the next desktop-start
// opens a fresh profile with the current default prefs. Used when a template is upgraded.
const ResetBrowserScript = `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 20 ]; do i=$((i + 1)); sleep 0.25; done
rm -rf /root/.mozilla /root/.config/mozilla /root/.cache/mozilla
true`

// BrowserPort is where Firefox listens for WebDriver BiDi inside a desktop with browser control.
const BrowserPort = 9222

// BrowserControlScript restarts Firefox with WebDriver BiDi on BrowserPort and fails unless it
// listens within 30 seconds. It is run in one desktop on request, never baked into the image:
// a browser with remote control on tells sites it is automated (navigator.webdriver is true).
// The page the desktop showed is lost.
const BrowserControlScript = `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 40 ]; do i=$((i + 1)); sleep 0.25; done
pkill -KILL -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 8 ]; do i=$((i + 1)); sleep 0.25; done
cd /tmp
: >/tmp/firefox.log
DISPLAY=:1 setsid nohup firefox-esr --new-instance --remote-debugging-port 9222 >>/tmp/firefox.log 2>&1 </dev/null &
i=0
until grep -q "WebDriver BiDi listening" /tmp/firefox.log 2>/dev/null || [ "$i" -ge 120 ]; do
  [ "$i" -lt 8 ] || pgrep -x firefox-esr >/dev/null || break
  i=$((i + 1)); sleep 0.25
done
grep -q "WebDriver BiDi listening" /tmp/firefox.log && exit 0
echo "Firefox did not report WebDriver BiDi listening" >&2
tail -n 5 /tmp/firefox.log >&2
exit 1`

// NormalBrowserScript undoes a failed BrowserControlScript: it stops any Firefox, then runs
// desktop-start, which starts only what is missing, so Firefox comes back without remote control.
const NormalBrowserScript = `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 40 ]; do i=$((i + 1)); sleep 0.25; done
pkill -KILL -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 8 ]; do i=$((i + 1)); sleep 0.25; done
desktop-start`
