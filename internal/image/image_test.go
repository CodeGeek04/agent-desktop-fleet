package image

import (
	"encoding/json"
	"encoding/xml"
	"fmt"
	"os"
	"regexp"
	"strconv"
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
			t.Errorf("%s: every field but Finish, BrowserControl and NormalBrowser must be set", o.Name)
		}
		if !strings.Contains(commands(o.Start), "Xvfb "+Display+" ") || !strings.Contains(commands(o.Start), geometry) {
			t.Errorf("%s: the start script must run Xvfb on %s with the default geometry %dx%d", o.Name, Display, Width, Height)
		}
		if strings.Contains(commands(o.Start), "pgrep -f") {
			t.Errorf("%s: the start script must match processes by name (pgrep -x), not by command line", o.Name)
		}
		if strings.Contains(commands(o.ResetBrowser), "pkill -f") {
			t.Errorf("%s: the browser reset must not use pkill -f, which can match its own shell", o.Name)
		}
		if !regexp.MustCompile(`^[0-9]+$`).MatchString(o.Version) {
			t.Errorf("%s: version %q must be a number", o.Name, o.Version)
		}
		if df, err := os.ReadFile(o.Name + "/Dockerfile"); err != nil {
			t.Errorf("%s: %v", o.Name, err)
		} else if !strings.Contains(string(df), "FROM "+o.Base) {
			t.Errorf("%s: the Dockerfile must start FROM %s", o.Name, o.Base)
		}
		if o.Name != Default && !strings.Contains(commands(o.Setup), "echo "+o.Name+" > /etc/adf-os") {
			t.Errorf("%s: setup must record its entry in /etc/adf-os, which restore reads", o.Name)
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

func TestDebianDesktop(t *testing.T) {
	for _, pkg := range []string{"xvfb", "openbox", "xdotool", "scrot", "firefox-esr",
		"fonts-noto-core", "fonts-wqy-microhei", "fonts-noto-color-emoji"} {
		if !strings.Contains(commands(Debian.Setup), pkg) {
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
		if !strings.Contains(commands(Ubuntu.Setup), pkg) {
			t.Errorf("setup script does not install %s", pkg)
		}
	}
	if strings.Contains(commands(Ubuntu.Setup), "google-chrome") {
		t.Error("Chrome must not be in the published image; install it in the finish script")
	}
	if !strings.Contains(commands(Ubuntu.Finish), "google-chrome-stable") {
		t.Error("finish script does not install google-chrome-stable")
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
		if !strings.Contains(commands(Ubuntu.Start), want) {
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

func TestUbuntuScriptsRepairInterruptedInstalls(t *testing.T) {
	for name, script := range map[string]string{"setup": Ubuntu.Setup, "finish": Ubuntu.Finish} {
		cmds := commands(script)
		repair, apt := strings.Index(cmds, "dpkg --configure -a"), strings.Index(cmds, "apt-get")
		if repair < 0 || repair > apt {
			t.Errorf("%s: dpkg --configure -a must run before the first apt-get", name)
		}
	}
}

func TestBrowserControlScripts(t *testing.T) {
	for _, o := range Catalog {
		if o.BrowserControl == "" {
			if o.NormalBrowser != "" {
				t.Errorf("%s: NormalBrowser is set without BrowserControl", o.Name)
			}
			continue
		}
		if o.NormalBrowser == "" {
			t.Errorf("%s: BrowserControl needs NormalBrowser to undo it", o.Name)
		}
		if !strings.Contains(o.BrowserControl, "--remote-debugging-port "+strconv.Itoa(BrowserPort)) {
			t.Errorf("%s: control script does not use port %d", o.Name, BrowserPort)
		}
		for name, s := range map[string]string{"control": o.BrowserControl, "normal": o.NormalBrowser} {
			if strings.ContainsAny(s, "'`") {
				t.Errorf("%s: %s script has a single quote or backtick", o.Name, name)
			}
		}
	}
	if Debian.BrowserControl == "" {
		t.Error("Debian must offer browser control")
	}
}

func TestDebianBrowserControl(t *testing.T) {
	if !strings.Contains(Debian.BrowserControl, `[ "$i" -lt 8 ] || pgrep -x firefox-esr >/dev/null || break`) {
		t.Error("control script must give a new Firefox a grace period before treating it as gone")
	}
	if !strings.Contains(Debian.BrowserControl, `echo "Firefox did not report WebDriver BiDi listening" >&2`) {
		t.Error("control script must never fail with an empty error")
	}
	for name, s := range map[string]string{"control": Debian.BrowserControl, "normal": Debian.NormalBrowser} {
		if !strings.Contains(s, "pkill -KILL -x firefox-esr") {
			t.Errorf("%s script does not force-kill a stuck Firefox", name)
		}
	}
}
