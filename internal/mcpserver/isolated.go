package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
)

type isolatedDesktop struct {
	name string

	mu      sync.Mutex
	created bool
	closed  bool
}

type isolatedCreateIn struct {
	Title       string `json:"title,omitempty" jsonschema:"what the desktop is for, shown to people in the console: one line, at most 80 characters. Used only by the call that creates the desktop."`
	Description string `json:"description,omitempty" jsonschema:"more detail for people, one line, at most 255 characters. Used only by the call that creates the desktop."`
	OS          string `json:"os,omitempty" jsonschema:"which desktop to create; omit for debian. Used only by the call that creates the desktop."`
}

type isolatedDesktopOut struct {
	Desktop string `json:"desktop"`
}

// isolatedCreateSchema is the isolated create_desktop's input schema, with os limited to the catalog.
func isolatedCreateSchema() *jsonschema.Schema {
	s, err := jsonschema.For[isolatedCreateIn](nil)
	if err != nil {
		panic(err) // isolatedCreateIn is fixed at compile time, so this cannot fail at run time
	}
	limitOS(s)
	return s
}

// RunIsolated serves one client, owns its disposable desktop, and cleans it up on disconnect.
func RunIsolated(ctx context.Context, f *fleet.Manager, opts Options, transport mcp.Transport) (err error) {
	var id [16]byte
	rand.Read(id[:])
	d := &isolatedDesktop{name: "session-" + hex.EncodeToString(id[:])}
	t := &tools{fleet: f, opts: opts, isolated: d, ensured: map[string]bool{}}
	server := t.newServer("Call create_desktop to prepare this connection's private Linux desktop; arguments are optional. " +
		"Use only the returned desktop ID with the action tools. The desktop is deleted when this connection closes.")
	mcp.AddTool(server, &mcp.Tool{
		Name: "create_desktop",
		Description: "Prepare this session's only desktop and return its ID and a screenshot. Repeated calls reuse it " +
			"and ignore their arguments. Choose its environment with os: " + catalogText() + ".",
		InputSchema: isolatedCreateSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "create_desktop", func(isolatedCreateIn) string { return d.name }, nil, t.createIsolated))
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

func (t *tools) createIsolated(ctx context.Context, req *mcp.CallToolRequest, in isolatedCreateIn) (*mcp.CallToolResult, isolatedDesktopOut, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	d := t.isolated
	opts, err := fleet.CreateOptions{Name: d.name, OS: in.OS, Title: in.Title, Description: in.Description}.Validate()
	if err != nil {
		return nil, isolatedDesktopOut{}, err
	}
	if err := d.ensure(ctx, t, opts); err != nil {
		return nil, isolatedDesktopOut{}, err
	}
	res, _, err := t.withScreenshot(ctx, d.name, nil, 0, fmt.Sprintf("session desktop %q", d.name))
	return res, isolatedDesktopOut{Desktop: d.name}, err
}

func (d *isolatedDesktop) ensure(ctx context.Context, t *tools, opts fleet.CreateOptions) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return errors.New("desktop session is closed")
	}
	if d.created {
		return nil
	}
	o, err := fleet.LookupOS(opts.OS)
	if err != nil {
		return err
	}
	opts.OS = o.Name
	if err := t.ensureTemplate(ctx, o.Name); err != nil {
		return err
	}
	if _, err := t.fleet.CreateDesktop(ctx, opts); err != nil {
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
