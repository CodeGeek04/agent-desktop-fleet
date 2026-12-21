// Package mcpserver exposes the desktop fleet as MCP tools.
package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/computer"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

// Options configures the server.
type Options struct {
	Version  string            // reported to clients
	Settle   time.Duration     // wait between an action and its follow-up screenshot
	Activity activity.Recorder // receives one event per tool call that touches a desktop; nil disables
}

// DefaultSettle gives pages a moment to react before the follow-up screenshot.
const DefaultSettle = 500 * time.Millisecond

type tools struct {
	fleet    *fleet.Manager
	opts     Options
	isolated *isolatedDesktop

	mu      sync.Mutex
	ensured map[string]bool // templates provisioned during this process's lifetime, by catalog entry

	quietMu sync.Mutex           // guards quietAt
	quietAt map[string]time.Time // last quiet activity mark per desktop
}

// New returns an MCP server whose tools manage and drive desktops through f.
func New(f *fleet.Manager, opts Options) *mcp.Server {
	t := &tools{fleet: f, opts: opts, ensured: map[string]bool{}}
	server := t.newServer(instructions())
	t.addLifecycle(server)
	t.addCommand(server)
	return server
}

// newServer returns a server with the action tools, which take a desktop name. Callers add
// the tools that manage desktops.
func (t *tools) newServer(instructions string) *mcp.Server {
	server := mcp.NewServer(&mcp.Implementation{
		Name:    "adf",
		Title:   "Agent desktop fleet",
		Version: t.opts.Version,
	}, &mcp.ServerOptions{
		Instructions: instructions,
	})
	t.addActions(server)
	return server
}

// instructions tells any MCP client how to use the fleet well: size the work to the
// computer, run desktops in parallel, let a human take over, and clean up afterwards.
func instructions() string {
	return fmt.Sprintf("Sandboxed Linux desktops (%dx%d) for computer use, in these environments (create_desktop's os): %s. Each desktop is an isolated "+
		"microVM and create_desktop usually takes about a second. Give each desktop a title saying what it is for "+
		"(people see it in the adf console; edit_desktop changes it) and leave out name: create_desktop then picks a desktop ID "+
		"such as d-7f3a2c1b and states it. Use that ID with the action tools and every other tool; "+
		"coordinates are pixels from the top-left corner and each action returns a screenshot.\n"+
		"Before creating several desktops, call fleet_status and stay within the room it reports. "+
		"Give each independent part of a task its own desktop, and if you can run subagents in parallel, "+
		"run one per desktop, each told its desktop ID and to use only that desktop.\n"+
		"For logins, captchas, payments or anything irreversible, ask the user to take over in the adf console "+
		"(adf console, at http://127.0.0.1:7300 by default) and wait for them with screenshot wait_seconds.\n"+
		"When the task is done, delete the desktops you created unless the user wants to keep them. "+
		"Never delete desktops you did not create unless the user asks.",
		image.Width, image.Height, catalogText())
}

func ptr[T any](v T) *T { return &v }

// ensureTemplate provisions a catalog entry's template once per process; later calls are free.
// t.mu guards only the ensured map, so a slow build of one OS never blocks another. The fleet
// serializes work per template, so two concurrent first calls for the same OS are safe: the
// second finds the template finished.
func (t *tools) ensureTemplate(ctx context.Context, osName string) error {
	if osName == "" {
		osName = image.Default
	}
	t.mu.Lock()
	done := t.ensured[osName]
	t.mu.Unlock()
	if done {
		return nil
	}
	if err := t.fleet.EnsureTemplate(ctx, osName); err != nil {
		return err
	}
	t.mu.Lock()
	t.ensured[osName] = true
	t.mu.Unlock()
	return nil
}

// computer returns the actions for a validated desktop name.
func (t *tools) computer(name string) (*computer.Computer, error) {
	if t.isolated != nil {
		if err := t.isolated.authorize(name); err != nil {
			return nil, err
		}
	}
	if err := fleet.ValidateName(name); err != nil {
		return nil, err
	}
	return t.fleet.Computer(name), nil
}

// explain turns runtime errors into messages an agent can act on.
func (t *tools) explain(name string, err error) error {
	if smolvm.IsNotFound(err) {
		if t.isolated != nil {
			return errors.New("this session's desktop was removed; reconnect to allocate a new one")
		}
		return fmt.Errorf("no running desktop named %q; call list_desktops or create_desktop", name)
	}
	return err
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

// withScreenshot returns note plus a screenshot of the desktop, unless want is false.
func (t *tools) withScreenshot(ctx context.Context, desktop string, want *bool, settle time.Duration, note string) (*mcp.CallToolResult, any, error) {
	res := &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: note}}}
	if want != nil && !*want {
		return res, nil, nil
	}
	if err := sleepCtx(ctx, settle); err != nil {
		return nil, nil, err
	}
	c, err := t.computer(desktop)
	if err != nil {
		return nil, nil, err
	}
	png, err := c.Screenshot(ctx)
	if err != nil {
		return nil, nil, t.explain(desktop, err)
	}
	res.Content = append(res.Content, &mcp.ImageContent{Data: png, MIMEType: "image/png"})
	return res, nil, nil
}

// heartbeat is how often a long tool call reports progress when nothing new happened.
var heartbeat = 10 * time.Second

// withProgress forwards fleet steps to the client as progress notifications, plus a
// heartbeat, so clients that reset their timeout on progress keep waiting through the
// first template build. It does nothing unless the client asked for progress.
func withProgress(ctx context.Context, req *mcp.CallToolRequest) (context.Context, func()) {
	if req == nil || req.Session == nil || req.Params == nil || req.Params.GetProgressToken() == nil {
		return ctx, func() {}
	}
	token := req.Params.GetProgressToken()
	var mu sync.Mutex
	count, last := 0.0, "working"
	started := time.Now()
	send := func(msg string) {
		mu.Lock()
		count++
		if msg != "" {
			last = msg
		} else {
			msg = fmt.Sprintf("%s (%s)", last, time.Since(started).Round(time.Second))
		}
		p := count
		mu.Unlock()
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: token, Message: msg, Progress: p})
	}
	done := make(chan struct{})
	hb := heartbeat
	go func() {
		ticker := time.NewTicker(hb)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				send("")
			}
		}
	}()
	return fleet.WithProgress(ctx, send), func() { close(done) }
}
