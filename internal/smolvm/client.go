// Package smolvm drives the smolvm CLI.
package smolvm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
)

// Machine is one entry of `smolvm machine ls --json`.
type Machine struct {
	Name          string            `json:"name"`
	State         string            `json:"state"`
	PID           int               `json:"pid"`
	Image         string            `json:"image"`
	CPUs          int               `json:"cpus"`
	MemoryMiB     int               `json:"memory_mib"`
	Labels        map[string]string `json:"labels"`
	Branchable    bool              `json:"branchable"`
	ParentMachine string            `json:"parent_machine"`
	CreatedAt     int64             `json:"created_at"`
	PortMappings  []PortMapping     `json:"port_mappings"`
}

// PortMapping is a guest port published on this computer's loopback.
type PortMapping struct {
	Host     int    `json:"host"`
	Guest    int    `json:"guest"`
	Protocol string `json:"protocol"`
}

// Client runs smolvm commands.
type Client struct {
	Bin    string
	Runner runner.Runner
}

// New returns a client for the smolvm binary at bin.
func New(bin string, r runner.Runner) *Client { return &Client{Bin: bin, Runner: r} }

// machine runs `smolvm machine SUB --error-format json ARGS...`.
func (c *Client) machine(ctx context.Context, stdin io.Reader, sub string, args ...string) ([]byte, error) {
	full := append([]string{"machine", sub, "--error-format", "json"}, args...)
	out, err := c.Runner.Run(ctx, stdin, c.Bin, full...)
	if err != nil {
		return out, parseError(err)
	}
	return out, nil
}

// List returns all machines.
func (c *Client) List(ctx context.Context) ([]Machine, error) {
	out, err := c.machine(ctx, nil, "ls", "--json")
	if err != nil {
		return nil, err
	}
	var ms []Machine
	if err := json.Unmarshal(out, &ms); err != nil {
		return nil, fmt.Errorf("parse smolvm machine ls: %w", err)
	}
	return ms, nil
}

// CreateOpts configures a new machine.
type CreateOpts struct {
	Name       string
	Image      string
	CPUs       int
	MemoryMiB  int
	OverlayGiB int
	Net        bool
	Labels     map[string]string
}

// BranchOpts configures a branch of a running branchable machine.
type BranchOpts struct {
	From   string
	Name   string
	Labels map[string]string
}

// labelArgs returns --label flags in a stable order.
func labelArgs(labels map[string]string) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var args []string
	for _, k := range keys {
		args = append(args, "--label", k+"="+labels[k])
	}
	return args
}

// Create defines a machine without starting it.
func (c *Client) Create(ctx context.Context, o CreateOpts) error {
	args := []string{"--name", o.Name, "--image", o.Image,
		"--cpus", strconv.Itoa(o.CPUs), "--mem", strconv.Itoa(o.MemoryMiB), "--overlay", strconv.Itoa(o.OverlayGiB)}
	if o.Net {
		args = append(args, "--net")
	}
	args = append(args, labelArgs(o.Labels)...)
	_, err := c.machine(ctx, nil, "create", args...)
	return err
}

// Start boots a machine. A branchable machine can be branched while it runs.
func (c *Client) Start(ctx context.Context, name string, branchable bool) error {
	args := []string{"--name", name}
	if branchable {
		args = append(args, "--branchable")
	}
	_, err := c.machine(ctx, nil, "start", args...)
	return err
}

// Branch creates a running copy-on-write child of a running branchable machine.
func (c *Client) Branch(ctx context.Context, o BranchOpts) error {
	args := append([]string{"--from", o.From, "--name", o.Name}, labelArgs(o.Labels)...)
	_, err := c.machine(ctx, nil, "branch", args...)
	return err
}

// PublishPort publishes a guest TCP port on host port `host` of this computer's loopback.
// It works on a running machine and applies at once.
func (c *Client) PublishPort(ctx context.Context, name string, host, guest int) error {
	_, err := c.machine(ctx, nil, "update", "--name", name, "-p", strconv.Itoa(host)+":"+strconv.Itoa(guest))
	return err
}

// Stop stops a machine.
func (c *Client) Stop(ctx context.Context, name string) error {
	_, err := c.machine(ctx, nil, "stop", "--name", name)
	return err
}

// ForceStop stops a machine at once, without syncing its filesystems, so writes not yet on
// disk are lost. It works where Stop cannot, such as on a machine an older smolvm started.
func (c *Client) ForceStop(ctx context.Context, name string) error {
	_, err := c.machine(ctx, nil, "stop", "--name", name, "--force")
	return err
}

// CheckpointOpts configures a checkpoint of a running machine.
type CheckpointOpts struct {
	Name   string // the running machine
	Output string // where to write it; smolvm requires a name ending in .checkpoint
	Store  string // optional directory whose unchanged chunks are reused; Output then becomes a directory
}

// Checkpoint saves a running machine, memory included, as a portable checkpoint that
// `machine create --from` restores on any host with the same CPU architecture. The machine
// pauses for a moment and keeps running. smolvm never overwrites an existing output.
func (c *Client) Checkpoint(ctx context.Context, o CheckpointOpts) error {
	args := []string{"--name", o.Name, "--output", o.Output}
	if o.Store != "" {
		args = append(args, "--store", o.Store)
	}
	_, err := c.machine(ctx, nil, "checkpoint", args...)
	return err
}

// RestoreOpts configures a machine created from a checkpoint.
type RestoreOpts struct {
	From   string // a .checkpoint file or directory
	Name   string
	Labels map[string]string
}

// Restore creates a stopped machine from a checkpoint. Starting it continues the saved
// execution: running programs and memory come back as they were.
func (c *Client) Restore(ctx context.Context, o RestoreOpts) error {
	args := append([]string{"--name", o.Name, "--from", o.From}, labelArgs(o.Labels)...)
	_, err := c.machine(ctx, nil, "create", args...)
	return err
}

// SetLabels sets labels on a machine, replacing any values the keys had. Labels are host-side
// metadata, so this works while the machine runs.
func (c *Client) SetLabels(ctx context.Context, name string, labels map[string]string) error {
	return c.UpdateLabels(ctx, name, labels, nil)
}

// UpdateLabels sets the labels in set and removes the keys in remove, in one smolvm command so
// that both changes happen or neither does. Like SetLabels, it works while the machine runs.
func (c *Client) UpdateLabels(ctx context.Context, name string, set map[string]string, remove []string) error {
	if len(set) == 0 && len(remove) == 0 {
		return nil
	}
	args := append([]string{"--name", name}, labelArgs(set)...)
	sorted := append([]string(nil), remove...)
	sort.Strings(sorted)
	for _, k := range sorted {
		args = append(args, "--remove-label", k)
	}
	_, err := c.machine(ctx, nil, "update", args...)
	return err
}

// Delete removes a machine. cascade also removes children branched from it.
func (c *Client) Delete(ctx context.Context, name string, cascade bool) error {
	args := []string{"--name", name, "--force"}
	if cascade {
		args = append(args, "--cascade")
	}
	_, err := c.machine(ctx, nil, "delete", args...)
	return err
}

// Exec runs argv inside a running machine and returns its stdout. A non-zero exit of the
// guest command comes back as *runner.ExitError with the guest's stderr.
func (c *Client) Exec(ctx context.Context, name string, stdin io.Reader, argv ...string) ([]byte, error) {
	args := []string{"--name", name}
	if stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, "--")
	args = append(args, argv...)
	return c.machine(ctx, stdin, "exec", args...)
}

// Version returns the output of `smolvm --version`, such as "smolvm 1.37.7".
func (c *Client) Version(ctx context.Context) (string, error) {
	out, err := c.Runner.Run(ctx, nil, c.Bin, "--version")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// MemoryStats is guest memory as reported by `smolvm machine stats`.
type MemoryStats struct {
	TotalBytes     int64 `json:"total_bytes"`
	UsedBytes      int64 `json:"used_bytes"`
	AvailableBytes int64 `json:"available_bytes"`
}

// Stats is a running machine's resource use, as seen inside the guest.
type Stats struct {
	CPUPercent float64     `json:"cpu_percent"`
	Memory     MemoryStats `json:"memory"`
}

// Stats samples a running machine's CPU and memory. It takes about half a second.
func (c *Client) Stats(ctx context.Context, name string) (Stats, error) {
	out, err := c.machine(ctx, nil, "stats", "--name", name, "--json")
	if err != nil {
		return Stats{}, err
	}
	var s Stats
	if err := json.Unmarshal(out, &s); err != nil {
		return Stats{}, fmt.Errorf("parse smolvm machine stats: %w", err)
	}
	return s, nil
}

// Pause saves a running machine's memory and disk, then stops it. Resume continues it
// exactly where it was. A paused machine uses no memory.
func (c *Client) Pause(ctx context.Context, name string) error {
	_, err := c.machine(ctx, nil, "pause", "--name", name)
	return err
}

// Resume continues a paused machine.
func (c *Client) Resume(ctx context.Context, name string) error {
	_, err := c.machine(ctx, nil, "resume", "--name", name)
	return err
}
