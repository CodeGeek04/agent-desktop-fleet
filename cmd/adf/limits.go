package main

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
)

// limitsFromEnv applies ADF_RESERVE_MB, ADF_DESKTOP_MB and ADF_MAX_DESKTOPS to l.
func limitsFromEnv(l fleet.Limits) (fleet.Limits, error) {
	for _, v := range []struct {
		env string
		set func(int64)
	}{
		{"ADF_RESERVE_MB", func(n int64) { l.ReserveBytes = n << 20 }},
		{"ADF_DESKTOP_MB", func(n int64) { l.DesktopBytes = n << 20 }},
		{"ADF_MAX_DESKTOPS", func(n int64) { l.MaxRunning = int(n) }},
	} {
		raw := os.Getenv(v.env)
		if raw == "" {
			continue
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || n < 0 {
			return l, fmt.Errorf("%s must be a non-negative whole number, got %q", v.env, raw)
		}
		v.set(n)
	}
	if l.DesktopBytes == 0 {
		return l, fmt.Errorf("ADF_DESKTOP_MB must be greater than 0")
	}
	return l, nil
}

// idleFromEnv returns how long a desktop may sit idle before it is paused (ADF_IDLE_PAUSE,
// a duration such as 10m; 0 turns pausing off). The same time also stops the templates other
// than Debian's that no new desktop has used.
func idleFromEnv() (time.Duration, error) {
	raw := os.Getenv("ADF_IDLE_PAUSE")
	if raw == "" {
		return 10 * time.Minute, nil
	}
	if raw == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("ADF_IDLE_PAUSE must be a duration such as 10m or 0 to turn it off, got %q", raw)
	}
	return d, nil
}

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
			idleTick(ctx, f, logPath, idle, time.Now())
		}
	}
}

// idleTick is one pass of runIdlePauser: it pauses idle desktops (only when there is an
// activity log) and stops idle templates other than the default.
func idleTick(ctx context.Context, f *fleet.Manager, logPath string, idle time.Duration, now time.Time) {
	began := time.Now()
	if logPath != "" {
		last, _ := activity.LastActive(logPath)
		_, _ = f.PauseIdle(ctx, last, idle, now)
	}
	// Pausing many desktops can take a while. A create that stamps a template meanwhile
	// would look like it is from the future relative to the stale now, which counts as
	// idle, so judge the templates at the time of this check.
	_, _ = f.StopIdleTemplates(ctx, idle, now.Add(time.Since(began)))
}

// humanDuration prints whole minutes as "10 min" and anything else as Go does ("45s").
func humanDuration(d time.Duration) string {
	if d >= time.Minute && d%time.Minute == 0 {
		return fmt.Sprintf("%d min", int(d/time.Minute))
	}
	return d.String()
}

// minSmolvm is the oldest smolvm adf recommends. Before 1.38 smolvm on Linux could not
// resume a paused branched desktop ("rewrite qcow2 backing: permission denied",
// smol-machines/smolvm#2477), and a paused desktop could then be neither stopped nor
// started, so pausing would strand it.
var minSmolvm = [3]int{1, 38, 0}

const upgradeSmolvm = "curl -sSL https://smolmachines.com/install.sh | bash"

// parseSmolvmVersion reads `smolvm --version` output such as "smolvm 1.41.4".
func parseSmolvmVersion(out string) ([3]int, bool) {
	var v [3]int
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return v, false
	}
	parts := strings.SplitN(strings.TrimPrefix(fields[len(fields)-1], "v"), ".", 3)
	if len(parts) != 3 {
		return v, false
	}
	for i, p := range parts {
		// Ignore a suffix such as "-rc1".
		if j := strings.IndexFunc(p, func(r rune) bool { return r < '0' || r > '9' }); j >= 0 {
			p = p[:j]
		}
		n, err := strconv.Atoi(p)
		if err != nil {
			return v, false
		}
		v[i] = n
	}
	return v, true
}

// olderThan reports whether version a comes before b.
func olderThan(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// pauseUnsupported explains why pausing does not work on this host, or returns "". Only
// Linux with a smolvm older than 1.38 (or one whose version cannot be read) is affected.
// ADF_PAUSE=1 forces pausing on.
func pauseUnsupported(goos string, smolvmVersion func() (string, error)) string {
	if os.Getenv("ADF_PAUSE") == "1" || goos != "linux" {
		return ""
	}
	out, err := smolvmVersion()
	if err != nil {
		return "the smolvm version could not be read"
	}
	v, ok := parseSmolvmVersion(out)
	if !ok {
		return fmt.Sprintf("the smolvm version %q could not be read", strings.TrimSpace(out))
	}
	if olderThan(v, minSmolvm) {
		return fmt.Sprintf("smolvm %d.%d.%d cannot resume paused desktops on Linux; upgrade it with: %s",
			v[0], v[1], v[2], upgradeSmolvm)
	}
	return ""
}
