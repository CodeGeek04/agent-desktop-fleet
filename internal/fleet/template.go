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
// the name adf used before the catalog existed, so existing templates carry on. An empty
// osName means image.Default.
func TemplateFor(osName string) string {
	if osName == "" || osName == image.Default {
		return TemplateName
	}
	return TemplateName + "-" + osName
}

// LookupOS resolves a catalog entry. An empty name means image.Default. An unknown name gives
// an error that wraps ErrUnknownOS and lists the catalog.
func LookupOS(name string) (image.OS, error) {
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

// isTemplateMachine reports whether machine is a catalog entry's template. It does not ask
// the runtime, so it holds even for a desktop whose name maps onto a template's machine name.
func isTemplateMachine(machine string) bool {
	for _, o := range image.Catalog {
		if machine == TemplateFor(o.Name) {
			return true
		}
	}
	return false
}

func unixNow() string { return strconv.FormatInt(time.Now().Unix(), 10) }

// touchTemplate records that a template other than the default's is in use now, so the idle
// loop leaves it running (see StopIdleTemplates). The label only advises that loop, so a
// failure is logged and never blocks the caller.
func (m *Manager) touchTemplate(ctx context.Context, o image.OS, name string) {
	if o.Name == image.Default {
		return
	}
	if err := m.RT.SetLabels(ctx, name, map[string]string{LabelUsed: unixNow()}); err != nil {
		m.logf(ctx, "could not mark template %s in use (%v); continuing", name, err)
	}
}

// checkTemplateRole refuses a machine at a non-default template's name that is not a template:
// a user desktop named "template-ubuntu" is the machine adf-template-ubuntu. The default
// entry's legacy name is left unchecked, since templates from older adf versions lack labels.
func checkTemplateRole(o image.OS, t *smolvm.Machine) error {
	if o.Name == image.Default || t.Labels[LabelRole] == RoleTemplate {
		return nil
	}
	return fmt.Errorf("machine %s is not an adf template (it may be a desktop named %s); delete it with 'adf rm %s' to use %s desktops",
		t.Name, strings.TrimPrefix(t.Name, DesktopPrefix), strings.TrimPrefix(t.Name, DesktopPrefix), o.Name)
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
		// Another adf process may have started it at the same moment and won.
		if now, ferr := m.find(ctx, t.Name); ferr == nil && now != nil && now.State == "running" && now.Branchable {
			return nil
		}
		return fmt.Errorf("start template: %w", err)
	}
	return nil
}

// EnsureTemplate creates and provisions a catalog entry's template if needed (osName; empty
// means image.Default) and leaves it running as a branch source.
func (m *Manager) EnsureTemplate(ctx context.Context, osName string) error {
	o, err := LookupOS(osName)
	if err != nil {
		return err
	}
	name := TemplateFor(o.Name)
	unlock, err := m.lockTemplate(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	t, err := m.find(ctx, name)
	if err != nil {
		return err
	}
	if t == nil || t.State != "running" {
		// The template takes a budget of its own beside the desktop about to branch from it.
		if err := m.checkMemory(2); err != nil {
			return err
		}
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
	} else {
		if err := checkTemplateRole(o, t); err != nil {
			return err
		}
		m.touchTemplate(ctx, o, name)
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

// provisionLock serializes the Setup and Finish scripts inside the guest. The per-template Go
// mutex only covers one adf process; two processes (for example two MCP servers) running a
// script at once would fail on the package manager's lock. The second caller waits here and
// then reruns the scripts, which are idempotent.
const provisionLock = "/run/adf-provision.lock"

// provision installs a catalog entry's desktop into its running template, skipping what is
// done: /etc/adf-image-version marks a finished template, and /etc/adf-base-version marks one
// whose Setup already ran (a prebuilt image, or an earlier attempt whose Finish failed).
func (m *Manager) provision(ctx context.Context, o image.OS, name string) error {
	if m.versionIs(ctx, name, "/etc/adf-image-version", o.Version) {
		return nil
	}
	if !m.versionIs(ctx, name, "/etc/adf-base-version", o.Version) {
		m.logf(ctx, "installing desktop packages (one time, a few minutes)")
		m.touchTemplate(ctx, o, name) // a long build must not look idle to another process
		err := m.runSteps(ctx, name,
			step{o.Setup, []string{"flock", provisionLock, "sh", "-c", "cat > /tmp/adf-setup.sh && sh /tmp/adf-setup.sh"}},
			step{"", []string{"sh", "-c", "echo " + o.Version + " > /etc/adf-base-version"}},
		)
		if err != nil {
			return err
		}
	}
	if o.Finish != "" {
		m.logf(ctx, "finishing the %s desktop on this computer (one time, about a minute)", o.Name)
		m.touchTemplate(ctx, o, name)
		err := m.runSteps(ctx, name,
			step{o.Finish, []string{"flock", provisionLock, "sh", "-c", "cat > /tmp/adf-finish.sh && sh /tmp/adf-finish.sh"}},
		)
		if err != nil {
			return fmt.Errorf("finish the %s desktop on this computer (it downloads software, so it needs internet access): %w", o.Name, err)
		}
	}
	// A process that waited on the lock may find another one finished the template meanwhile.
	// Going on would kill the browser in a template that process may already be using.
	if m.versionIs(ctx, name, "/etc/adf-image-version", o.Version) {
		return nil
	}
	m.touchTemplate(ctx, o, name) // the last steps are quick, but keep the stamp fresh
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
	o, err := LookupOS(osName)
	if err != nil {
		return err
	}
	name := TemplateFor(o.Name)
	unlock, err := m.lockTemplate(ctx, name)
	if err != nil {
		return err
	}
	defer unlock()
	t, err := m.find(ctx, name)
	if err != nil {
		return err
	}
	if t == nil {
		if o.Name == image.Default {
			return fmt.Errorf("no %s desktop template yet: run 'adf init' first", o.Name)
		}
		return fmt.Errorf("no %s desktop template yet: run 'adf init --os %s' first", o.Name, o.Name)
	}
	if err := checkTemplateRole(o, t); err != nil {
		return err
	}
	if t.State != "running" {
		if err := m.checkMemory(2); err != nil {
			return err
		}
	}
	m.touchTemplate(ctx, o, name)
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
			return fmt.Errorf("no %s window in %s after %s: %w", class, machine, m.ReadyTimeout, err)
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

// templatesIn reports each entry's template. A machine at a non-default template's name that
// is not a template (a desktop named template-ubuntu, made before such names were reserved)
// does not count: the entry is missing.
func templatesIn(ms []smolvm.Machine) []TemplateStatus {
	out := make([]TemplateStatus, 0, len(image.Catalog))
	for _, o := range image.Catalog {
		st := TemplateStatus{OS: o.Name, State: "missing"}
		if t := findIn(ms, TemplateFor(o.Name)); t != nil && checkTemplateRole(o, t) == nil {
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
// A template whose lock is held (a create or build in this process) or whose provisioning
// lock is held in the guest (a build in another process) is in use and is left alone.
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
		if m.stopIfIdle(ctx, o, name, idle, now) {
			stopped = append(stopped, o.Name)
		}
	}
	return stopped, nil
}

// stopIfIdle stops one template if, read again under its lock, it is still idle and not being
// built. It reports whether this call stopped it.
func (m *Manager) stopIfIdle(ctx context.Context, o image.OS, name string, idle time.Duration, now time.Time) bool {
	lock := m.templateLock(name)
	if !lock.TryLock() {
		return false // in use in this process; do not stall the loop behind a build
	}
	defer lock.Unlock()
	// Read the template again: a create, possibly in another adf process, may have just used it.
	t, err := m.find(ctx, name)
	if err != nil || !templateIdle(t, idle, now) {
		return false
	}
	// Another process may be building the template: its stamp only covers one step, and the
	// guest lock is free between steps. So the template must also be finished: the image marker
	// holds the current version. One command checks both; any failure means busy or unfinished.
	probe := []string{"flock", "-n", provisionLock, "sh", "-c", `test "$(cat /etc/adf-image-version 2>/dev/null)" = "$1"`, "sh", o.Version}
	if _, err := m.RT.Exec(ctx, name, nil, probe...); err != nil {
		return false
	}
	how := "no record of use"
	if used, ok := templateUsed(t, now); ok {
		how = "idle for " + now.Sub(used).Round(time.Second).String()
	}
	m.logf(ctx, "stopping the %s template (%s, limit %s)", o.Name, how, idle)
	if err := m.RT.Stop(ctx, name); err != nil {
		if t2, ferr := m.find(ctx, name); ferr == nil && (t2 == nil || t2.State != "running") {
			return false // another process stopped it first
		}
		m.logf(ctx, "could not stop the %s template: %v", o.Name, err)
		return false
	}
	return true
}

// clockSkew is how far in the future an adf.used stamp may be before it is not believed.
const clockSkew = time.Minute

// templateUsed returns when t was last used, if its adf.used label holds a usable time: a
// number that is not more than clockSkew after now.
func templateUsed(t *smolvm.Machine, now time.Time) (time.Time, bool) {
	secs, err := strconv.ParseInt(t.Labels[LabelUsed], 10, 64)
	if err != nil {
		return time.Time{}, false
	}
	used := time.Unix(secs, 0)
	if used.After(now.Add(clockSkew)) {
		return time.Time{}, false
	}
	return used, true
}

// templateIdle reports whether t is a running template last used at least idle before now. A
// template with no usable adf.used label counts as idle. A machine at a template's name that is
// not a template (a desktop named template-ubuntu, made before such names were reserved) never is.
func templateIdle(t *smolvm.Machine, idle time.Duration, now time.Time) bool {
	if t == nil || t.State != "running" || t.Labels[LabelRole] != RoleTemplate {
		return false
	}
	used, ok := templateUsed(t, now)
	return !ok || now.Sub(used) >= idle
}
