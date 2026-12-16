package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
)

type isolatedDesktop struct {
	name string

	mu      sync.Mutex
	created bool
	closed  bool
}

type isolatedDesktopOut struct {
	Desktop string `json:"desktop"`
}

// RunIsolated serves one client, owns its disposable desktop, and cleans it up on disconnect.
func RunIsolated(ctx context.Context, f *fleet.Manager, opts Options, transport mcp.Transport) (err error) {
	var id [16]byte
	rand.Read(id[:])
	d := &isolatedDesktop{name: "session-" + hex.EncodeToString(id[:])}
	t := &tools{fleet: f, opts: opts, isolated: d}
	server := t.newServer("Call create_desktop with no arguments to prepare this connection's private Linux desktop. " +
		"Use only the returned desktop name with the action tools. The desktop is deleted when this connection closes.")
	mcp.AddTool(server, &mcp.Tool{
		Name:        "create_desktop",
		Description: "Prepare this session's only desktop and return its name and a screenshot. Repeated calls reuse it.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "create_desktop", func(struct{}) string { return d.name }, nil, t.createIsolated))
	defer func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if cleanupErr := d.close(cleanupCtx, f); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("clean up desktop %q: %w", d.name, cleanupErr))
		}
	}()
	return server.Run(ctx, transport)
}

func (d *isolatedDesktop) authorize(name string) error {
	if name != d.name {
		return errors.New("desktop is not assigned to this server")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.created || d.closed {
		return errors.New("this session's desktop is not available")
	}
	return nil
}

func (t *tools) createIsolated(ctx context.Context, req *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, isolatedDesktopOut, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	d := t.isolated
	if err := d.ensure(ctx, t); err != nil {
		return nil, isolatedDesktopOut{}, err
	}
	res, _, err := t.withScreenshot(ctx, d.name, nil, 0, fmt.Sprintf("session desktop %q", d.name))
	return res, isolatedDesktopOut{Desktop: d.name}, err
}

func (d *isolatedDesktop) ensure(ctx context.Context, t *tools) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("desktop session is closed")
	}
	if d.created {
		return nil
	}
	if err := t.ensureTemplate(ctx); err != nil {
		return err
	}
	if _, err := t.fleet.CreateDesktop(ctx, d.name); err != nil {
		return err
	}
	d.created = true
	return nil
}

func (d *isolatedDesktop) close(ctx context.Context, f *fleet.Manager) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.closed = true
	if !d.created {
		return nil
	}
	err := f.Delete(ctx, d.name)
	if errors.Is(err, fleet.ErrNotFound) {
		return nil
	}
	return err
}
