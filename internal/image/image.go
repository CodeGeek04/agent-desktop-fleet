// Package image holds the desktops adf can create: a catalog with one entry per desktop
// environment (distribution, desktop and browser), their provisioning scripts, and the display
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
	// Name is used in --os, the adf.os label, release tags and ADF_IMAGE_<NAME>. The default
	// entry keeps the names from before the catalog (tag image-vN, ADF_IMAGE, template adf-template).
	Name    string
	Summary string // one line for adf os and tool descriptions
	Base    string // OCI image the template is built from when no prebuilt image is available
	// Version is written to /etc/adf-image-version once a template is provisioned. Bump it
	// whenever this entry's scripts change, then push the matching image tag.
	Version string
	Setup   string // installs the desktop; runs in the Dockerfile, or when building from Base
	// Finish, when set, runs in the template on the user's computer after Setup, for parts that may not be
	// redistributed in a published image (Google Chrome).
	Finish       string
	Start        string // installed in the guest as /usr/local/bin/desktop-start
	ResetBrowser string // stops the browser and deletes its profile, so the next start opens a fresh one
	WindowClass  string // X window class of the browser; the desktop is ready once it shows a window
	// BrowserControl, when set, restarts the browser with WebDriver BiDi listening on BrowserPort
	// and fails unless it listens soon. It runs in one desktop on request, never in the image: a
	// browser with remote control on tells sites it is automated, and changing it needs no new
	// Version. Empty means the entry does not offer browser control.
	BrowserControl string
	// NormalBrowser undoes a failed BrowserControl: it stops the browser and starts it again
	// without remote control. It is set whenever BrowserControl is.
	NormalBrowser string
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
	WindowClass:    "firefox",
	BrowserControl: firefoxBrowserControl,
	NormalBrowser:  firefoxNormalBrowser,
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

// Catalog lists every entry, the default first. The entries are read-only.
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

// BrowserPort is where the browser listens for WebDriver BiDi inside a desktop with browser control.
const BrowserPort = 9222

// firefoxBrowserControl is Debian's BrowserControl: it restarts Firefox with WebDriver BiDi on
// BrowserPort and fails unless it listens within 30 seconds (navigator.webdriver is then true).
// The page the desktop showed is lost.
const firefoxBrowserControl = `pkill -x firefox-esr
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

// firefoxNormalBrowser is Debian's NormalBrowser: it stops any Firefox, then runs desktop-start,
// which starts only what is missing, so Firefox comes back without remote control.
const firefoxNormalBrowser = `pkill -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 40 ]; do i=$((i + 1)); sleep 0.25; done
pkill -KILL -x firefox-esr
i=0
while pgrep -x firefox-esr >/dev/null && [ "$i" -lt 8 ]; do i=$((i + 1)); sleep 0.25; done
desktop-start`
