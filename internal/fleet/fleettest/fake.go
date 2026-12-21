// Package fleettest provides an in-memory runtime for testing code built on the fleet package.
package fleettest

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// Fake is a concurrency-safe in-memory fleet.Runtime that records a readable call log.
type Fake struct {
	mu       sync.Mutex
	Machines map[string]*smolvm.Machine
	calls    []string
	// ExecFunc decides each Exec result. Nil means success with empty output.
	// It is called without the lock held, so it must be safe for concurrent use.
	ExecFunc func(name, stdin string, argv []string) ([]byte, error)
	// StartFunc, if set, runs inside Start (with the fake locked) before it takes effect; a
	// non-nil error fails the start.
	StartFunc func(name string, branchable bool) error
	// StartDelay makes Start take time, like a real boot, so tests can expose races.
	StartDelay time.Duration
	// StatsFunc decides each Stats result. Nil returns zero stats.
	StatsFunc func(name string) (smolvm.Stats, error)
	// StopFunc, when set, can make a stop fail: a non-nil error leaves the machine running.
	// force tells a ForceStop from a Stop.
	StopFunc func(name string, force bool) error
	// BranchFunc, when set, can make a branch fail: a non-nil error creates nothing.
	BranchFunc func(o smolvm.BranchOpts) error
	// ListFunc, when set, can make List fail: a non-nil error returns no machines.
	ListFunc func() error
	// SetLabelsFunc, when set, can make SetLabels fail: a non-nil error changes nothing.
	SetLabelsFunc func(name string, labels map[string]string) error
	// UpdateLabelsFunc, when set, can make UpdateLabels fail: a non-nil error changes nothing.
	UpdateLabelsFunc func(name string, set map[string]string, remove []string) error
	// PublishFunc, when set, can make PublishPort fail: a non-nil error publishes nothing.
	PublishFunc func(name string, host, guest int) error
}

// New returns an empty Fake.
func New() *Fake { return &Fake{Machines: map[string]*smolvm.Machine{}} }

// Calls returns a copy of the call log.
func (f *Fake) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *Fake) record(s string) { f.calls = append(f.calls, s) }

func labelString(labels map[string]string) string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, k+"="+labels[k])
	}
	return strings.Join(parts, ",")
}

// List implements fleet.Runtime.
func (f *Fake) List(context.Context) ([]smolvm.Machine, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ListFunc != nil {
		if err := f.ListFunc(); err != nil {
			return nil, err
		}
	}
	out := make([]smolvm.Machine, 0, len(f.Machines))
	for _, m := range f.Machines {
		c := *m
		// A copy, as smolvm gives: what a caller holds does not change with later calls.
		c.Labels = make(map[string]string, len(m.Labels))
		for k, v := range m.Labels {
			c.Labels[k] = v
		}
		out = append(out, c)
	}
	return out, nil
}

// Create implements fleet.Runtime.
func (f *Fake) Create(_ context.Context, o smolvm.CreateOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("create " + o.Name)
	f.Machines[o.Name] = &smolvm.Machine{Name: o.Name, State: "stopped", Labels: o.Labels, Image: o.Image}
	return nil
}

// Start implements fleet.Runtime.
func (f *Fake) Start(_ context.Context, name string, branchable bool) error {
	f.mu.Lock()
	f.record(fmt.Sprintf("start %s branchable=%v", name, branchable))
	delay := f.StartDelay
	f.mu.Unlock()
	time.Sleep(delay)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.StartFunc != nil {
		if err := f.StartFunc(name, branchable); err != nil {
			return err
		}
	}
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("vm not found: %s", name)
	}
	m.State, m.Branchable = "running", branchable
	return nil
}

// Branch implements fleet.Runtime.
func (f *Fake) Branch(_ context.Context, o smolvm.BranchOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("branch %s->%s %s", o.From, o.Name, labelString(o.Labels)))
	if f.BranchFunc != nil {
		if err := f.BranchFunc(o); err != nil {
			return err
		}
	}
	if _, ok := f.Machines[o.Name]; ok {
		return fmt.Errorf("machine %s already exists", o.Name)
	}
	f.Machines[o.Name] = &smolvm.Machine{Name: o.Name, State: "running", Labels: o.Labels, ParentMachine: o.From}
	return nil
}

// Stop implements fleet.Runtime.
func (f *Fake) Stop(_ context.Context, name string) error { return f.stop(name, false) }

// ForceStop implements fleet.Runtime.
func (f *Fake) ForceStop(_ context.Context, name string) error { return f.stop(name, true) }

func (f *Fake) stop(name string, force bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if force {
		f.record("force-stop " + name)
	} else {
		f.record("stop " + name)
	}
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("vm not found: %s", name)
	}
	if f.StopFunc != nil {
		if err := f.StopFunc(name, force); err != nil {
			return err
		}
	}
	m.State = "stopped"
	return nil
}

// Delete implements fleet.Runtime.
func (f *Fake) Delete(_ context.Context, name string, cascade bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("delete %s cascade=%v", name, cascade))
	delete(f.Machines, name)
	return nil
}

// Exec implements fleet.Runtime.
func (f *Fake) Exec(_ context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error) {
	in := ""
	if stdin != nil {
		b, err := io.ReadAll(stdin)
		if err != nil {
			return nil, err
		}
		in = string(b)
	}
	f.mu.Lock()
	f.record("exec " + name + " " + strings.Join(argv, " "))
	fn := f.ExecFunc
	m, known := f.Machines[name]
	stopped := known && m.State != "running"
	f.mu.Unlock()
	if stopped {
		// Like smolvm: exec into a stopped machine fails with a generic error.
		return nil, &smolvm.Error{Code: "SMOLVM_ERROR", Message: "machine '" + name + "' is not running"}
	}
	if fn != nil {
		return fn(name, in, argv)
	}
	return nil, nil
}

// Stats implements fleet.Runtime. Calls are not added to the call log, because metrics
// collectors poll in the background and would make logs nondeterministic.
func (f *Fake) Stats(_ context.Context, name string) (smolvm.Stats, error) {
	f.mu.Lock()
	fn := f.StatsFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(name)
	}
	return smolvm.Stats{}, nil
}

// Pause implements fleet.Runtime.
func (f *Fake) Pause(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("pause " + name)
	m, ok := f.Machines[name]
	if !ok || m.State != "running" {
		return fmt.Errorf("machine %s is not running", name)
	}
	m.State = "paused"
	return nil
}

// Resume implements fleet.Runtime.
func (f *Fake) Resume(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record("resume " + name)
	m, ok := f.Machines[name]
	if !ok || m.State != "paused" {
		return fmt.Errorf("machine %s is not paused", name)
	}
	m.State = "running"
	return nil
}

// Checkpoint implements fleet.Runtime. Like smolvm, it needs a running machine.
func (f *Fake) Checkpoint(_ context.Context, o smolvm.CheckpointOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec := "checkpoint " + o.Name + " to " + o.Output
	if o.Store != "" {
		rec += " store=" + o.Store
	}
	f.record(rec)
	m, ok := f.Machines[o.Name]
	if !ok || m.State != "running" {
		return &smolvm.Error{Code: "SMOLVM_ERROR", Message: "machine '" + o.Name + "' must be running"}
	}
	return nil
}

// Restore implements fleet.Runtime. The new machine is stopped, like after smolvm's create --from.
func (f *Fake) Restore(_ context.Context, o smolvm.RestoreOpts) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("restore %s from %s %s", o.Name, o.From, labelString(o.Labels)))
	if _, ok := f.Machines[o.Name]; ok {
		return fmt.Errorf("machine %s already exists", o.Name)
	}
	f.Machines[o.Name] = &smolvm.Machine{Name: o.Name, State: "stopped", Labels: o.Labels}
	return nil
}

// PublishPort implements fleet.Runtime.
func (f *Fake) PublishPort(_ context.Context, name string, host, guest int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.record(fmt.Sprintf("publish %s %d:%d", name, host, guest))
	if f.PublishFunc != nil {
		if err := f.PublishFunc(name, host, guest); err != nil {
			return err
		}
	}
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("machine %s not found", name)
	}
	m.PortMappings = append(m.PortMappings, smolvm.PortMapping{Host: host, Guest: guest, Protocol: "tcp"})
	return nil
}

// SetLabels implements fleet.Runtime. It records "label NAME k=v,...".
func (f *Fake) SetLabels(_ context.Context, name string, labels map[string]string) error {
	if len(labels) == 0 {
		return nil
	}
	if f.SetLabelsFunc != nil {
		if err := f.SetLabelsFunc(name, labels); err != nil {
			return err
		}
	}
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

// UpdateLabels implements fleet.Runtime. It records "relabel NAME k=v,... -k1 -k2" with the
// removed keys sorted, and makes both changes or neither.
func (f *Fake) UpdateLabels(_ context.Context, name string, set map[string]string, remove []string) error {
	if len(set) == 0 && len(remove) == 0 {
		return nil
	}
	if f.UpdateLabelsFunc != nil {
		if err := f.UpdateLabelsFunc(name, set, remove); err != nil {
			return err
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	sorted := append([]string(nil), remove...)
	sort.Strings(sorted)
	desc := "relabel " + name
	if len(set) > 0 {
		desc += " " + labelString(set)
	}
	for _, k := range sorted {
		desc += " -" + k
	}
	f.record(desc)
	m, ok := f.Machines[name]
	if !ok {
		return fmt.Errorf("vm not found: %s", name)
	}
	next := make(map[string]string, len(m.Labels)+len(set))
	for k, v := range m.Labels {
		next[k] = v
	}
	for k, v := range set {
		next[k] = v
	}
	for _, k := range remove {
		delete(next, k)
	}
	m.Labels = next
	return nil
}
