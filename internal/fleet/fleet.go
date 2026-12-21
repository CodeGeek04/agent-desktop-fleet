// Package fleet manages the desktop template and the desktops branched from it.
package fleet

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/computer"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/host"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// Names and labels used on the runtime.
const (
	TemplateName  = "adf-template" // the default entry's template; other entries add "-NAME" (see TemplateFor)
	DesktopPrefix = "adf-"
	LabelRole     = "adf.role"
	LabelOS       = "adf.os" // catalog entry of a template or desktop; desktops without it are image.Default
	// LabelUsed is unix seconds when a template other than the default was last used. Branched
	// desktops inherit their template's labels, so adf.used on a desktop is stale and
	// meaningless; only role=template machines are judged by it.
	LabelUsed    = "adf.used"
	RoleTemplate = "template"
	RoleDesktop  = "desktop"
)

// Runtime is what the fleet needs from a VM runtime. *smolvm.Client implements it.
type Runtime interface {
	List(ctx context.Context) ([]smolvm.Machine, error)
	Create(ctx context.Context, opts smolvm.CreateOpts) error
	Start(ctx context.Context, name string, branchable bool) error
	Branch(ctx context.Context, opts smolvm.BranchOpts) error
	Stop(ctx context.Context, name string) error
	ForceStop(ctx context.Context, name string) error
	Delete(ctx context.Context, name string, cascade bool) error
	Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error)
	Stats(ctx context.Context, name string) (smolvm.Stats, error)
	Pause(ctx context.Context, name string) error
	Resume(ctx context.Context, name string) error
	Checkpoint(ctx context.Context, opts smolvm.CheckpointOpts) error
	Restore(ctx context.Context, opts smolvm.RestoreOpts) error
	SetLabels(ctx context.Context, name string, labels map[string]string) error
	UpdateLabels(ctx context.Context, name string, set map[string]string, remove []string) error
	PublishPort(ctx context.Context, name string, host, guest int) error
}

// Errors callers can test with errors.Is.
var (
	ErrInvalidName = errors.New("invalid desktop name")
	ErrNotFound    = errors.New("no desktop named")
	ErrExists      = errors.New("desktop already exists")
	ErrNoCapacity  = errors.New("not enough room on this computer")
	ErrUnknownOS   = errors.New("unknown OS")
)

// Limits keep the host responsive. A desktop is refused when the host would drop below
// ReserveBytes of available memory after giving the desktop DesktopBytes, or when
// MaxRunning desktops already run.
type Limits struct {
	ReserveBytes int64 `json:"reserve_bytes"`
	DesktopBytes int64 `json:"desktop_bytes"`
	MaxRunning   int   `json:"max_running"` // 0 means no fixed cap
}

// DefaultLimits keeps 2 GiB for the host and budgets 512 MiB per desktop: measured idle
// desktops use 200 to 450 MB of host memory, and heavy pages can briefly use more.
func DefaultLimits() Limits {
	return Limits{ReserveBytes: 2 << 30, DesktopBytes: 512 << 20}
}

// Manager creates, lists, drives and removes desktops.
type Manager struct {
	RT           Runtime
	Log          io.Writer                  // progress messages; nil for silence
	ReadyTimeout time.Duration              // how long to wait for the template desktop
	Poll         time.Duration              // readiness poll interval
	Settle       time.Duration              // extra wait after the desktop first appears, so windows finish drawing
	Limits       Limits                     // admission limits for new and waking desktops
	Host         func() (host.Stats, error) // host probe; nil disables memory checks
	// PrebuiltImage, when set, returns a local file of a catalog entry's prebuilt desktop image
	// for a new template, reporting download progress. An empty path means: build the template
	// from the entry's Base image. On error the template is built from Base too.
	PrebuiltImage func(ctx context.Context, o image.OS, progress func(string)) (string, error)
	// PauseUnsupported, when set, explains why desktops cannot be paused on this host. Sleep
	// then stops desktops instead, and PauseIdle does nothing.
	PauseUnsupported string
	// FreePort returns a free TCP port on this computer's loopback, for publishing a guest port.
	FreePort func() (int, error)
	// TemplateLockPath coordinates template changes with other processes using the same fleet.
	// If unset, template operations are only serialized within this manager.
	TemplateLockPath string

	mu        sync.Mutex             // guards templates
	templates map[string]*sync.Mutex // one lock per template machine (see templateLock)

	noPauseLogged sync.Map // machine name -> true once PauseIdle has said it skips the desktop
	browserGates  sync.Map // machine name -> chan struct{} (cap 1): one EnableBrowserControl per desktop
}

// NewManager returns a Manager with default settings.
func NewManager(rt Runtime, log io.Writer) *Manager {
	return &Manager{
		RT: rt, Log: log,
		ReadyTimeout: 60 * time.Second, Poll: 200 * time.Millisecond, Settle: 2 * time.Second,
		Limits: DefaultLimits(), FreePort: freeLoopbackPort,
	}
}

var nameRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`)

// ValidateName checks a name that refers to a desktop, new or existing. It refuses only the
// exact name "template", so desktops made before templates were per OS stay usable.
func ValidateName(name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("%w %q: use 1 to 40 lowercase letters, digits or dashes, not starting or ending with a dash", ErrInvalidName, name)
	}
	if name == "template" {
		return fmt.Errorf("%w %q: this name is reserved", ErrInvalidName, name)
	}
	return nil
}

// ValidateNewName checks a name for a desktop about to be created. On top of ValidateName it
// refuses names starting with "template-": desktop template-ubuntu would be the machine
// adf-template-ubuntu, which is a template's name.
func ValidateNewName(name string) error {
	if err := ValidateName(name); err != nil {
		return err
	}
	if strings.HasPrefix(name, "template-") {
		return fmt.Errorf("%w %q: \"template\" and names starting with \"template-\" are reserved", ErrInvalidName, name)
	}
	return nil
}

type progressKey struct{}

// WithProgress returns a context whose long-running fleet operations (building the template,
// starting a desktop) report each step to fn as well as to the Manager's log.
func WithProgress(ctx context.Context, fn func(msg string)) context.Context {
	return context.WithValue(ctx, progressKey{}, fn)
}

func (m *Manager) logf(ctx context.Context, format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if m.Log != nil {
		fmt.Fprintln(m.Log, msg)
	}
	if fn, ok := ctx.Value(progressKey{}).(func(string)); ok && fn != nil {
		fn(msg)
	}
}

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

// Desktop is one agent desktop.
type Desktop struct {
	Name    string // the desktop's ID, such as "a" or "d-7f3a2c1b": unique, fixed, used by every tool
	Machine string // runtime machine name, such as "adf-a"
	State   string // runtime state, such as "running" or "stopped"
	OS      string // catalog entry, such as "debian" or "ubuntu"
	// BrowserPort is the loopback port of this computer published for the desktop's browser
	// (guest port image.BrowserPort), or 0. The browser listens on it only after
	// EnableBrowserControl has run since the desktop last started.
	BrowserPort int
	Title       string // free text for people, such as "Checkout test, user 2"; may repeat; empty means none
	Description string // longer free text; empty means none
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// CreateOptions describes a new desktop. Every field is optional.
type CreateOptions struct {
	Name        string // the desktop's ID; empty picks "d-" and 8 random hex characters
	OS          string // catalog entry; empty means image.Default
	Title       string // see CleanTitle
	Description string // see CleanDescription
}

// Validate checks the name (when one is given), title and description, and returns the options
// with the text trimmed. Front ends call it before any slow template work; CreateDesktop calls it
// as well. It leaves OS alone: LookupOS checks that.
func (o CreateOptions) Validate() (CreateOptions, error) {
	if o.Name != "" {
		if err := ValidateNewName(o.Name); err != nil {
			return o, err
		}
	}
	var err error
	if o.Title, err = CleanTitle(o.Title); err != nil {
		return o, err
	}
	if o.Description, err = CleanDescription(o.Description); err != nil {
		return o, err
	}
	return o, nil
}

// CreateDesktop branches a new running desktop from the warm template of a catalog entry.
// Without a name it picks a free ID, which the returned Desktop carries.
func (m *Manager) CreateDesktop(ctx context.Context, opts CreateOptions) (Desktop, error) {
	opts, err := opts.Validate()
	if err != nil {
		return Desktop{}, err
	}
	o, err := LookupOS(opts.OS)
	if err != nil {
		return Desktop{}, err
	}
	template := TemplateFor(o.Name)
	ms, err := m.RT.List(ctx)
	if err != nil {
		return Desktop{}, err
	}
	name := opts.Name
	if name == "" {
		if name, err = freeID(ms); err != nil {
			return Desktop{}, err
		}
	} else if findIn(ms, DesktopPrefix+name) != nil {
		return Desktop{}, fmt.Errorf("%w: %q", ErrExists, name)
	}
	machine := DesktopPrefix + name
	need := 1
	if t := findIn(ms, template); t != nil && t.State != "running" {
		need = 2 // the template starts as well; a missing one gets WarmTemplate's advice
	}
	if err := m.checkCapacity(ctx, need); err != nil {
		return Desktop{}, err
	}
	if err := m.WarmTemplate(ctx, o.Name); err != nil {
		return Desktop{}, err
	}
	labels := map[string]string{LabelRole: RoleDesktop, LabelOS: o.Name}
	if opts.Title != "" {
		labels[LabelTitle] = opts.Title
	}
	if opts.Description != "" {
		labels[LabelDescription] = opts.Description
	}
	branch := smolvm.BranchOpts{From: template, Name: machine, Labels: labels}
	err = m.RT.Branch(ctx, branch)
	if err != nil {
		// Another process's idle loop may have stopped the template just after WarmTemplate.
		if t, ferr := m.find(ctx, template); ferr == nil && t != nil && t.State != "running" {
			if werr := m.WarmTemplate(ctx, o.Name); werr != nil {
				return Desktop{}, werr
			}
			err = m.RT.Branch(ctx, branch)
		}
	}
	if err != nil {
		return Desktop{}, fmt.Errorf("branch desktop %q: %w", name, err)
	}
	return Desktop{Name: name, Machine: machine, State: "running", OS: o.Name, Title: opts.Title, Description: opts.Description}, nil
}

// newID returns a candidate desktop ID: "d-" and 8 random lowercase hex characters. Tests replace it.
var newID = func() string {
	var b [4]byte
	_, _ = rand.Read(b[:]) // never fails on supported platforms
	return "d-" + hex.EncodeToString(b[:])
}

// freeID picks an ID that no machine in ms has. A clash is very unlikely, but each one gets a
// fresh try.
func freeID(ms []smolvm.Machine) (string, error) {
	for range 8 {
		if id := newID(); findIn(ms, DesktopPrefix+id) == nil {
			return id, nil
		}
	}
	return "", errors.New("could not find a free desktop ID; try again, or give the desktop a name")
}

// List returns all desktops sorted by name.
func (m *Manager) List(ctx context.Context) ([]Desktop, error) {
	ms, err := m.RT.List(ctx)
	if err != nil {
		return nil, err
	}
	var out []Desktop
	for _, mc := range ms {
		if mc.Labels[LabelRole] != RoleDesktop || !strings.HasPrefix(mc.Name, DesktopPrefix) {
			continue
		}
		out = append(out, desktopOf(mc))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// desktopOf describes a desktop's machine.
func desktopOf(mc smolvm.Machine) Desktop {
	return Desktop{Name: strings.TrimPrefix(mc.Name, DesktopPrefix), Machine: mc.Name, State: mc.State, OS: labeledOS(mc),
		BrowserPort: browserPort(mc), Title: shown(mc.Labels[LabelTitle], MaxTitle), Description: shown(mc.Labels[LabelDescription], MaxDescription)}
}

// errNoDesktop is the error for a name that is not a desktop a client may act on.
func errNoDesktop(name string) error { return fmt.Errorf("%w %q", ErrNotFound, name) }

func (m *Manager) mustFind(ctx context.Context, name string) (*smolvm.Machine, error) {
	if err := ValidateName(name); err != nil {
		return nil, err
	}
	mc, err := m.find(ctx, DesktopPrefix+name)
	if err != nil {
		return nil, err
	}
	if mc == nil || mc.Labels[LabelRole] == RoleTemplate {
		// A template is never a desktop, even when a desktop's name maps onto its machine name.
		return nil, fmt.Errorf("%w %q", ErrNotFound, name)
	}
	return mc, nil
}

// Stop stops a desktop.
func (m *Manager) Stop(ctx context.Context, name string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	return m.RT.Stop(ctx, mc.Name)
}

// Start makes a desktop usable again. A paused desktop resumes exactly where it was. A
// stopped desktop keeps its disk (files, browser profile) but not its memory, so it boots
// and its screen session restarts.
func (m *Manager) Start(ctx context.Context, name string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	switch mc.State {
	case "running":
	case "paused":
		if err := m.checkCapacity(ctx, 1); err != nil {
			return err
		}
		m.logf(ctx, "resuming desktop %q", name)
		if err := m.RT.Resume(ctx, mc.Name); err != nil {
			return fmt.Errorf("resume %q: %w", name, err)
		}
		return m.waitDesktopReady(ctx, mc.Name, osOf(*mc).WindowClass)
	default:
		if err := m.checkCapacity(ctx, 1); err != nil {
			return err
		}
		m.logf(ctx, "starting desktop %q", name)
		if err := m.RT.Start(ctx, mc.Name, false); err != nil {
			return fmt.Errorf("start %q: %w", name, err)
		}
	}
	m.logf(ctx, "starting the screen session in %q", name)
	if _, err := m.RT.Exec(ctx, mc.Name, nil, "desktop-start"); err != nil {
		return fmt.Errorf("start desktop session in %q: %w", name, err)
	}
	return m.waitDesktopReady(ctx, mc.Name, osOf(*mc).WindowClass)
}

// Sleep frees a running desktop's memory: it pauses the desktop where pausing works, and
// stops it otherwise (files kept, open windows closed). It reports "paused" or "stopped".
func (m *Manager) Sleep(ctx context.Context, name string) (string, error) {
	if err := m.refuseBrowserControl(ctx, name, "paused"); err != nil {
		return "", err
	}
	if m.PauseUnsupported != "" {
		return "stopped", m.Stop(ctx, name)
	}
	return "paused", m.Pause(ctx, name)
}

// Pause saves a running desktop's memory to disk and frees it. Any action resumes it.
func (m *Manager) Pause(ctx context.Context, name string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	if browserPort(*mc) != 0 {
		return browserNoPause{name, "paused"}
	}
	if mc.State != "running" {
		return nil
	}
	return m.RT.Pause(ctx, mc.Name)
}

// refuseBrowserControl fails for a desktop with browser control, which smolvm cannot pause or save.
func (m *Manager) refuseBrowserControl(ctx context.Context, name, verb string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	if browserPort(*mc) != 0 {
		return browserNoPause{name, verb}
	}
	return nil
}

// Delete stops a desktop if it runs and removes it. A desktop that will not stop cleanly
// (for example one an older smolvm started) is removed anyway: its files are going away.
func (m *Manager) Delete(ctx context.Context, name string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	if mc.State == "running" {
		if err := m.RT.Stop(ctx, mc.Name); err != nil {
			m.logf(ctx, "stopping desktop %q failed (%v); removing it anyway", name, err)
		}
	}
	return m.RT.Delete(ctx, mc.Name, false)
}

// Save writes a copy of a desktop, memory included, to path, which must end in
// .checkpoint. Restore brings it back here or on another computer with the same CPU
// architecture (an Apple silicon Mac's copy also restores on arm64 Linux), with its
// windows and programs as they were. With store set, chunks already saved there are reused,
// so desktops from the same template cost only their differences, and path becomes a
// directory on the store's filesystem. A running desktop pauses for about half a second; a
// paused or stopped one is woken for the save and put back as it was.
func (m *Manager) Save(ctx context.Context, name, path, store string) error {
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return err
	}
	if browserPort(*mc) != 0 {
		return browserNoPause{name, "saved"}
	}
	was := mc.State
	if was != "running" {
		if err := m.Start(ctx, name); err != nil {
			return fmt.Errorf("wake %q to save it: %w", name, err)
		}
	}
	// Read the labels again: waking takes a while, and the title may have changed meanwhile.
	if now, err := m.find(ctx, mc.Name); err == nil && now != nil {
		mc = now
	}
	m.saveMeta(ctx, name, *mc)
	m.logf(ctx, "saving desktop %q to %s", name, path)
	err = m.RT.Checkpoint(ctx, smolvm.CheckpointOpts{Name: mc.Name, Output: path, Store: store})
	if err != nil {
		err = fmt.Errorf("save %q: %w", name, err)
	}
	var back error
	switch was {
	case "paused":
		back = m.RT.Pause(ctx, mc.Name)
	case "stopped":
		back = m.RT.Stop(ctx, mc.Name)
	}
	if back != nil && err == nil {
		err = fmt.Errorf("saved %q, but putting it back to %s failed: %w", name, was, back)
	}
	return err
}

// Restore creates a desktop named name from a copy that Save wrote, and continues it where
// it was saved. An empty name picks a free ID, which the returned Desktop carries. The copy
// does not need this computer's template. The restored desktop keeps its catalog entry (OS),
// title and description.
func (m *Manager) Restore(ctx context.Context, path, name string) (Desktop, error) {
	if name != "" {
		if err := ValidateNewName(name); err != nil {
			return Desktop{}, err
		}
	}
	ms, err := m.RT.List(ctx)
	if err != nil {
		return Desktop{}, err
	}
	if name == "" {
		if name, err = freeID(ms); err != nil {
			return Desktop{}, err
		}
	} else if findIn(ms, DesktopPrefix+name) != nil {
		return Desktop{}, fmt.Errorf("%w: %q", ErrExists, name)
	}
	machine := DesktopPrefix + name
	if err := m.checkCapacity(ctx, 1); err != nil {
		return Desktop{}, err
	}
	m.logf(ctx, "restoring desktop %q from %s", name, path)
	err = m.RT.Restore(ctx, smolvm.RestoreOpts{From: path, Name: machine, Labels: map[string]string{LabelRole: RoleDesktop}})
	if err != nil {
		return Desktop{}, fmt.Errorf("restore %q: %w", name, err)
	}
	// Cleanup must survive a cancelled request, or a half-restored desktop is left behind.
	cleanup := func() {
		if err := m.RT.Delete(context.WithoutCancel(ctx), machine, false); err != nil {
			m.logf(ctx, "could not remove the half-restored desktop %q (%v); run 'adf rm %s'", name, err, name)
		}
	}
	if err := m.RT.Start(ctx, machine, false); err != nil {
		cleanup() // leave nothing half made, so the same restore can be tried again
		return Desktop{}, fmt.Errorf("start restored desktop %q: %w", name, err)
	}
	o, err := m.restoredOS(ctx, machine)
	var meta guestMeta
	if err == nil {
		meta = m.restoredMeta(ctx, name, machine)
		labels := map[string]string{}
		if o.Name != image.Debian.Name {
			// A missing label already means Debian, so Debian restores stay as they were.
			labels[LabelOS] = o.Name
		}
		if meta.Title != "" {
			labels[LabelTitle] = meta.Title
		}
		if meta.Description != "" {
			labels[LabelDescription] = meta.Description
		}
		err = m.RT.SetLabels(ctx, machine, labels)
		if err != nil && meta != (guestMeta{}) {
			// The title is the guest's text: losing it is better than losing the restore.
			m.logf(ctx, "could not label %q with its title and description (%v); restoring it without them", name, err)
			meta = guestMeta{}
			delete(labels, LabelTitle)
			delete(labels, LabelDescription)
			err = m.RT.SetLabels(ctx, machine, labels)
		}
	}
	if err != nil {
		cleanup()
		return Desktop{}, fmt.Errorf("restore %q: %w", name, err)
	}
	if err := m.waitDesktopReady(ctx, machine, o.WindowClass); err != nil {
		return Desktop{}, err
	}
	return Desktop{Name: name, Machine: machine, State: "running", OS: o.Name, Title: meta.Title, Description: meta.Description}, nil
}

// restoredOS reads a restored desktop's catalog entry from /etc/adf-os. smolvm checkpoints do
// not keep labels, so the guest is the only record. The Debian image never writes the file,
// so a missing or empty one means Debian. An OS name is a few bytes, so 64 is plenty.
func (m *Manager) restoredOS(ctx context.Context, machine string) (image.OS, error) {
	out, err := m.readGuestFile(ctx, machine, "/etc/adf-os", 64)
	if err != nil {
		return image.OS{}, err
	}
	name := strings.TrimSpace(string(out))
	if name == "" {
		return image.Debian, nil
	}
	o, ok := image.Lookup(name)
	if !ok {
		if len(name) > 40 {
			name = name[:40]
		}
		return image.OS{}, fmt.Errorf("this checkpoint holds a %q desktop, which this version of adf does not know; upgrade adf", name)
	}
	return o, nil
}

// Exec runs argv inside a desktop and returns its stdout.
func (m *Manager) Exec(ctx context.Context, name string, argv ...string) ([]byte, error) {
	return m.ExecStdin(ctx, name, nil, argv...)
}

// ExecStdin runs argv inside a desktop with stdin as its input and returns its stdout.
func (m *Manager) ExecStdin(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error) {
	if isTemplateMachine(DesktopPrefix + name) {
		return nil, errNoDesktop(name)
	}
	return m.RT.Exec(ctx, DesktopPrefix+name, stdin, argv...)
}

// Computer returns the computer-use actions for a desktop. An action on a stopped desktop
// (for example after the host rebooted) starts it and retries once, so agents are not stuck.
func (m *Manager) Computer(name string) *computer.Computer {
	machine := DesktopPrefix + name
	exec := func(ctx context.Context, stdin io.Reader, argv ...string) ([]byte, error) {
		if isTemplateMachine(machine) {
			return nil, errNoDesktop(name)
		}
		out, err := m.RT.Exec(ctx, machine, stdin, argv...)
		if err == nil || stdin != nil || !m.isAsleep(ctx, machine, err) {
			return out, err
		}
		m.logf(ctx, "desktop %q is not running; waking it", name)
		if serr := m.Start(ctx, name); serr != nil {
			return out, fmt.Errorf("%w (starting the stopped desktop also failed: %v)", err, serr)
		}
		return m.RT.Exec(ctx, machine, stdin, argv...)
	}
	return computer.New(exec, computer.Screen{Display: image.Display, Width: image.Width, Height: image.Height})
}

// Stats returns a running desktop's CPU and memory use, as seen inside the guest.
func (m *Manager) Stats(ctx context.Context, name string) (smolvm.Stats, error) {
	if err := ValidateName(name); err != nil {
		return smolvm.Stats{}, err
	}
	if isTemplateMachine(DesktopPrefix + name) {
		return smolvm.Stats{}, errNoDesktop(name)
	}
	return m.RT.Stats(ctx, DesktopPrefix+name)
}

// GuestMemory is memory inside a desktop. UsedBytes leaves out pages the host has taken back
// through the balloon: smolvm memory is elastic, and the guest counts ballooned pages as used.
type GuestMemory struct {
	TotalBytes int64
	UsedBytes  int64
}

// Memory reads a running desktop's memory use from /proc/meminfo.
func (m *Manager) Memory(ctx context.Context, name string) (GuestMemory, error) {
	if err := ValidateName(name); err != nil {
		return GuestMemory{}, err
	}
	if isTemplateMachine(DesktopPrefix + name) {
		return GuestMemory{}, errNoDesktop(name)
	}
	out, err := m.RT.Exec(ctx, DesktopPrefix+name, nil, "cat", "/proc/meminfo")
	if err != nil {
		return GuestMemory{}, err
	}
	return parseMeminfo(out)
}

func parseMeminfo(data []byte) (GuestMemory, error) {
	kib := map[string]int64{}
	for _, line := range strings.Split(string(data), "\n") {
		key, rest, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		if n, err := strconv.ParseInt(fields[0], 10, 64); err == nil {
			kib[key] = n
		}
	}
	total, okTotal := kib["MemTotal"]
	avail, okAvail := kib["MemAvailable"]
	if !okTotal || !okAvail {
		return GuestMemory{}, errors.New("meminfo: missing MemTotal or MemAvailable")
	}
	used := total - avail - kib["Balloon"]
	if used < 0 {
		used = 0
	}
	return GuestMemory{TotalBytes: total * 1024, UsedBytes: used * 1024}, nil
}

// isAsleep reports whether err came from smolvm and the machine exists but is paused or stopped.
func (m *Manager) isAsleep(ctx context.Context, machine string, err error) bool {
	var se *smolvm.Error
	if !errors.As(err, &se) || smolvm.IsNotFound(err) {
		return false
	}
	mc, ferr := m.find(ctx, machine)
	return ferr == nil && mc != nil && mc.State != "running"
}

func isDesktop(mc smolvm.Machine) bool {
	return mc.Labels[LabelRole] == RoleDesktop && strings.HasPrefix(mc.Name, DesktopPrefix)
}

// labeledOS is a machine's catalog entry as its label records it. Desktops made before the
// catalog have no label and are Debian. Unlike osOf, it passes unknown labels through on
// purpose: List reports what the label says.
func labeledOS(mc smolvm.Machine) string {
	if v := mc.Labels[LabelOS]; v != "" {
		return v
	}
	return image.Debian.Name
}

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
	return m.checkMemory(need)
}

// checkMemory refuses work that needs need desktop budgets of memory (2 when a template has
// to start as well) when the host does not have them beyond its reserve.
func (m *Manager) checkMemory(need int) error {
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

// HumanBytes formats a size such as "1.5 GB" or "512 MB".
func HumanBytes(b int64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%d MB", b>>20)
}

// Capacity is how full the host is and how many more desktops fit.
type Capacity struct {
	Host        host.Stats       `json:"host"`
	HostKnown   bool             `json:"host_known"`
	Limits      Limits           `json:"limits"`
	Running     int              `json:"running"`
	Paused      int              `json:"paused"`
	Stopped     int              `json:"stopped"`
	MoreThatFit int              `json:"more_that_fit"` // -1 when unknown
	Templates   []TemplateStatus `json:"templates"`
}

// Capacity reports host memory and CPU, desktops by state, and how many more fit now.
func (m *Manager) Capacity(ctx context.Context) (Capacity, error) {
	ms, err := m.RT.List(ctx)
	if err != nil {
		return Capacity{}, err
	}
	c := Capacity{Limits: m.Limits, MoreThatFit: -1, Templates: templatesIn(ms)}
	for _, mc := range ms {
		if !isDesktop(mc) {
			continue
		}
		switch mc.State {
		case "running":
			c.Running++
		case "paused":
			c.Paused++
		default:
			c.Stopped++
		}
	}
	if m.Host != nil {
		if hs, err := m.Host(); err == nil {
			c.Host, c.HostKnown = hs, true
			fit := int64(0)
			if m.Limits.DesktopBytes > 0 {
				fit = (hs.AvailableMemBytes - m.Limits.ReserveBytes) / m.Limits.DesktopBytes
			}
			c.MoreThatFit = int(max(fit, 0))
		}
	}
	if m.Limits.MaxRunning > 0 {
		room := max(m.Limits.MaxRunning-c.Running, 0)
		if c.MoreThatFit < 0 || room < c.MoreThatFit {
			c.MoreThatFit = room
		}
	}
	return c, nil
}

// PauseIdle pauses running desktops whose latest action is older than idle. lastActive maps
// desktop names to their latest action; desktops without one count from their creation.
func (m *Manager) PauseIdle(ctx context.Context, lastActive map[string]time.Time, idle time.Duration, now time.Time) ([]string, error) {
	if m.PauseUnsupported != "" {
		return nil, nil
	}
	ms, err := m.RT.List(ctx)
	if err != nil {
		return nil, err
	}
	var paused []string
	for _, mc := range ms {
		if !isDesktop(mc) || mc.State != "running" {
			continue
		}
		name := strings.TrimPrefix(mc.Name, DesktopPrefix)
		var last time.Time
		if mc.CreatedAt > 0 {
			last = time.Unix(mc.CreatedAt, 0)
		}
		if t, ok := lastActive[name]; ok && t.After(last) {
			last = t
		}
		if last.IsZero() || now.Sub(last) < idle {
			continue
		}
		if browserPort(mc) != 0 {
			if _, seen := m.noPauseLogged.LoadOrStore(mc.Name, true); !seen {
				m.logf(ctx, "not pausing idle desktop %q: it has browser control and smolvm cannot resume it", name)
			}
			continue
		}
		m.logf(ctx, "pausing idle desktop %q (no activity for %s)", name, now.Sub(last).Round(time.Minute))
		if err := m.RT.Pause(ctx, mc.Name); err != nil {
			m.logf(ctx, "could not pause %q: %v", name, err)
			continue
		}
		paused = append(paused, name)
	}
	return paused, nil
}

// lockBrowser takes the gate of one machine, or gives up when ctx ends. Call the returned
// function to release it.
func (m *Manager) lockBrowser(ctx context.Context, machine string) (func(), error) {
	g, _ := m.browserGates.LoadOrStore(machine, make(chan struct{}, 1))
	gate := g.(chan struct{})
	select {
	case gate <- struct{}{}:
		return func() { <-gate }, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// EnableBrowserControl restarts the browser in a running desktop with WebDriver BiDi on (the
// desktop's image.OS.BrowserControl), publishes it on a free loopback port of this computer, and
// returns that port. Connect to ws://127.0.0.1:PORT/session with the header
// "Host: 127.0.0.1:9222": Firefox refuses any other Host. Calling it again restarts the browser
// and keeps the port. If it fails, the desktop is left with a normal browser (no remote control).
// A desktop whose OS has no BrowserControl script fails with ErrNoBrowserControl before anything
// runs in it. Calls for different desktops run in parallel.
func (m *Manager) EnableBrowserControl(ctx context.Context, name string) (int, error) {
	if err := ValidateName(name); err != nil {
		return 0, err
	}
	unlock, err := m.lockBrowser(ctx, DesktopPrefix+name)
	if err != nil {
		return 0, fmt.Errorf("browser control in %q: %w", name, err)
	}
	defer unlock()
	mc, err := m.mustFind(ctx, name)
	if err != nil {
		return 0, err
	}
	// An unknown label is an OS this adf has no script for, not Debian: look it up as written.
	o, ok := image.Lookup(mc.Labels[LabelOS])
	if !ok {
		return 0, fmt.Errorf("%w for desktop %q: this adf does not know the OS %q, only %s (Firefox) offers it",
			ErrNoBrowserControl, name, mc.Labels[LabelOS], image.Debian.Name)
	}
	if o.BrowserControl == "" {
		return 0, fmt.Errorf("%w for desktop %q: %s desktops do not offer it yet, only %s (Firefox)",
			ErrNoBrowserControl, name, o.Name, image.Debian.Name)
	}
	if mc.State != "running" {
		return 0, fmt.Errorf("desktop %q is %s, not running", name, mc.State)
	}
	m.logf(ctx, "restarting the browser in %q with browser control", name)
	port, err := m.enableBrowserControl(ctx, mc, o)
	if err != nil {
		err = fmt.Errorf("browser control in %q: %w", name, err)
		m.logf(ctx, "browser control failed in %q; starting the normal browser again", name)
		// A fresh context, so a cancelled caller still gets a working browser back.
		rctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), m.ReadyTimeout+15*time.Second)
		defer cancel()
		if rerr := m.restoreNormalBrowser(rctx, mc.Name, o); rerr != nil {
			err = fmt.Errorf("%w (and could not restore the normal browser: %w)", err, notRestored{rerr})
		}
		return 0, err
	}
	return port, nil
}

// ErrNoBrowserControl marks a desktop whose OS has no browser control scripts
// (image.OS.BrowserControl), such as Ubuntu with Chrome. EnableBrowserControl then runs nothing.
var ErrNoBrowserControl = errors.New("no browser control")

// ErrBrowserControlNoPause marks a refusal to pause or save a desktop with browser control:
// its port is published on a template that runs on TSI networking, and smolvm cannot restore
// a checkpoint of such a machine (and then cannot stop it either).
var ErrBrowserControlNoPause = errors.New("desktop has browser control")

// browserNoPause is the refusal's error: its own text, matching ErrBrowserControlNoPause.
type browserNoPause struct{ name, verb string }

func (e browserNoPause) Error() string {
	return fmt.Sprintf("desktop %q has browser control and cannot be %s: smolvm cannot resume it (stop or delete it instead)", e.name, e.verb)
}
func (e browserNoPause) Is(target error) bool { return target == ErrBrowserControlNoPause }

// ErrBrowserNotRestored marks an EnableBrowserControl failure after which the normal browser could
// not be started again, so the desktop may have no browser. Test with errors.Is.
var ErrBrowserNotRestored = errors.New("the normal browser was not restored")

// notRestored keeps the restore error's own text while matching ErrBrowserNotRestored.
type notRestored struct{ err error }

func (e notRestored) Error() string        { return e.err.Error() }
func (e notRestored) Unwrap() error        { return e.err }
func (e notRestored) Is(target error) bool { return target == ErrBrowserNotRestored }

func (m *Manager) enableBrowserControl(ctx context.Context, mc *smolvm.Machine, o image.OS) (int, error) {
	if _, err := m.RT.Exec(ctx, mc.Name, nil, "sh", "-c", o.BrowserControl); err != nil {
		return 0, fmt.Errorf("start the browser with remote control: %w", err)
	}
	if err := m.waitDesktopReady(ctx, mc.Name, o.WindowClass); err != nil {
		return 0, err
	}
	if port := browserPort(*mc); port != 0 {
		return port, nil
	}
	ms, err := m.RT.List(ctx)
	if err != nil {
		return 0, err
	}
	taken := map[int]bool{}
	for _, o := range ms {
		for _, p := range o.PortMappings {
			taken[p.Host] = true
		}
	}
	// freeLoopbackPort can race with another program, so one failed publish is retried with a new port.
	var pubErr error
	for attempt := 0; attempt < 2; attempt++ {
		var port int
		for try := 0; ; try++ {
			if port, err = m.FreePort(); err != nil {
				return 0, fmt.Errorf("find a free port: %w", err)
			}
			if !taken[port] {
				break
			}
			if try >= 5 {
				return 0, errors.New("find a free port: only ports already published were offered")
			}
		}
		taken[port] = true
		if pubErr = m.RT.PublishPort(ctx, mc.Name, port, image.BrowserPort); pubErr == nil {
			return port, nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return 0, fmt.Errorf("publish the port: %w", pubErr)
}

// restoreNormalBrowser starts the browser without remote control after a failed enable.
func (m *Manager) restoreNormalBrowser(ctx context.Context, machine string, o image.OS) error {
	if _, err := m.RT.Exec(ctx, machine, nil, "sh", "-c", o.NormalBrowser); err != nil {
		return err
	}
	return m.waitDesktopReady(ctx, machine, o.WindowClass)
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
// before smolvm does; publishing then fails.
func freeLoopbackPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
