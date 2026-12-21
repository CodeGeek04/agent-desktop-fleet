package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
)

type desktopInfo struct {
	Name        string `json:"name" jsonschema:"the desktop's ID, which every other tool takes"`
	Title       string `json:"title,omitempty" jsonschema:"free text for people; absent when there is none"`
	Description string `json:"description,omitempty" jsonschema:"longer free text; absent when there is none"`
	State       string `json:"state"`
	OS          string `json:"os"`
	// BidiURL is set only for a desktop with browser control.
	BidiURL string `json:"bidi_url,omitempty" jsonschema:"WebDriver BiDi URL of the desktop's Firefox; send Host: 127.0.0.1:9222. Shown while the desktop runs; absent without browser control."`
}

type createIn struct {
	Name           string `json:"name,omitempty" jsonschema:"the desktop's ID: 1 to 40 lowercase letters, digits or dashes, unique on this computer. Usually leave it out: adf then picks a free ID such as d-7f3a2c1b and the reply states it."`
	Title          string `json:"title,omitempty" jsonschema:"what the desktop is for, shown to people in the console, such as \"Checkout test, user 2\": one line, at most 80 characters; titles may repeat"`
	Description    string `json:"description,omitempty" jsonschema:"more detail for people, one line, at most 255 characters"`
	OS             string `json:"os,omitempty" jsonschema:"which desktop to create (see the tool description); omit for debian"`
	BrowserControl bool   `json:"browser_control,omitempty" jsonschema:"Debian only (os \"debian\", with Firefox): ubuntu desktops do not offer it yet. Leave off unless a program on this computer will connect over WebDriver BiDi (for example to record network requests and console messages); the screenshot and action tools do not need it. Sites can tell such a browser is automated. It adds about 4 seconds to the create. It ends if the desktop is stopped and started. Clients must send the header Host: 127.0.0.1:9222."`
}

// createSchema is create_desktop's input schema: the inferred one, with os limited to the catalog.
func createSchema() *jsonschema.Schema {
	s, err := jsonschema.For[createIn](nil)
	if err != nil {
		panic(err) // createIn is fixed at compile time, so this cannot fail at run time
	}
	limitOS(s)
	return s
}

// limitOS limits a create schema's os property to the catalog.
func limitOS(s *jsonschema.Schema) {
	names := make([]any, 0, len(image.Catalog))
	for _, n := range image.Names() {
		names = append(names, n)
	}
	s.Properties["os"].Enum = names
	s.Properties["os"].Description = "which desktop to create (see the tool description); omit for " + image.Default
	s.Properties["os"].Default = json.RawMessage(strconv.Quote(image.Default))
}

// catalogText lists the desktop environments for descriptions, such as
// "debian (Debian 13 with openbox and Firefox ESR, the default), ubuntu (...)".
func catalogText() string {
	parts := make([]string, 0, len(image.Catalog))
	for _, o := range image.Catalog {
		p := o.Name + " (" + o.Summary
		if o.Name == image.Default {
			p += ", the default"
		}
		parts = append(parts, p+")")
	}
	return strings.Join(parts, ", ")
}

type listOut struct {
	Desktops []desktopInfo `json:"desktops"`
}

type nameIn struct {
	Name string `json:"name" jsonschema:"the desktop's ID, as create_desktop or list_desktops gave it"`
}

type editIn struct {
	Desktop     string  `json:"desktop" jsonschema:"the desktop's ID, as create_desktop or list_desktops gave it"`
	Title       *string `json:"title,omitempty" jsonschema:"new title: one line, at most 80 characters; an empty string removes it; leave it out to keep the current one"`
	Description *string `json:"description,omitempty" jsonschema:"new description: one line, at most 255 characters; an empty string removes it; leave it out to keep the current one"`
}

func (t *tools) addLifecycle(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name: "list_desktops",
		Description: "List all desktops with the ID (name), title and description, state (running, paused or stopped) and os of each. " +
			"A desktop created with browser_control also shows bidi_url while it runs; after a stop and start it no longer works.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)},
	}, t.listDesktops)

	mcp.AddTool(s, &mcp.Tool{
		Name: "create_desktop",
		Description: "Create a new running desktop and return a screenshot of it. Each desktop is an isolated microVM " +
			"and starts with its browser open. Choose its environment with os: " + catalogText() + ". The first desktop " +
			"of each os on this computer builds its template, which takes a few minutes; later creates take about " +
			"a second, or several seconds if that os has been idle. Give it a title saying what it is for, and " +
			"leave out name to get an automatic ID; the reply states the ID, which every other tool takes.",
		InputSchema: createSchema(),
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), OpenWorldHint: ptr(false)},
	}, recorded(t, "create_desktop", createName, createDetail, t.createDesktop))

	mcp.AddTool(s, &mcp.Tool{
		Name: "edit_desktop",
		Description: "Change or remove a desktop's title and description, which people see in the console. " +
			"It works in any state and does not wake a paused or stopped desktop. The ID never changes.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "edit_desktop", editName, editDetail, t.editDesktop))

	mcp.AddTool(s, &mcp.Tool{
		Name: "pause_desktop",
		Description: "Pause a desktop to free its memory and CPU. It keeps everything, including open windows, " +
			"and the next action on it (or start_desktop) resumes it in a few seconds. Idle desktops are paused automatically. " +
			"A desktop created with browser_control cannot be paused (smolvm cannot resume it) and is never paused automatically: delete it when done.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "pause_desktop", nameOf, nil, t.pauseDesktop))

	mcp.AddTool(s, &mcp.Tool{
		Name: "fleet_status",
		Description: "Show this computer's room for desktops: memory and CPU, desktops running, paused and stopped, " +
			"the limits, how many more desktops fit now, and each os template's state; a missing template means the " +
			"first create of that os takes a few minutes. Check it before creating several desktops.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true, OpenWorldHint: ptr(false)},
	}, t.fleetStatus)

	mcp.AddTool(s, &mcp.Tool{
		Name: "start_desktop",
		Description: "Resume a paused desktop or start a stopped one, and return a screenshot. Actions on a " +
			"paused or stopped desktop wake it automatically, so this is only needed to warm one up ahead of time.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(false), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "start_desktop", nameOf, nil, t.startDesktop))

	mcp.AddTool(s, &mcp.Tool{
		Name:        "delete_desktop",
		Description: "Stop and permanently delete a desktop and everything on it.",
		Annotations: &mcp.ToolAnnotations{DestructiveHint: ptr(true), IdempotentHint: true, OpenWorldHint: ptr(false)},
	}, recorded(t, "delete_desktop", nameOf, nil, t.deleteDesktop))
}

func (t *tools) listDesktops(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, listOut, error) {
	ds, err := t.fleet.List(ctx)
	if err != nil {
		return nil, listOut{}, err
	}
	out := listOut{Desktops: []desktopInfo{}}
	for _, d := range ds {
		info := desktopInfo{Name: d.Name, Title: d.Title, Description: d.Description, State: d.State, OS: d.OS}
		if d.BrowserPort != 0 && d.State == "running" {
			info.BidiURL = bidiURL(d.BrowserPort)
		}
		out.Desktops = append(out.Desktops, info)
	}
	return nil, out, nil
}

func (t *tools) createDesktop(ctx context.Context, req *mcp.CallToolRequest, in createIn) (*mcp.CallToolResult, any, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	start := time.Now()
	// Resolve the OS first so an unknown one fails before any template work.
	o, err := fleet.LookupOS(in.OS)
	if err != nil {
		return nil, nil, err
	}
	// Refuse browser control before any template work as well: an Ubuntu template build takes minutes.
	if in.BrowserControl && o.BrowserControl == "" {
		return nil, nil, fmt.Errorf("browser_control works only with os %q (Firefox); %s desktops do not offer it yet", image.Debian.Name, o.Name)
	}
	opts, err := fleet.CreateOptions{Name: in.Name, OS: o.Name, Title: in.Title, Description: in.Description}.Validate()
	if err != nil {
		return nil, nil, err
	}
	if err := t.ensureTemplate(ctx, o.Name); err != nil {
		return nil, nil, err
	}
	d, err := t.fleet.CreateDesktop(ctx, opts)
	if err != nil {
		return nil, nil, err
	}
	setActivityDesktop(ctx, d.Name)
	var extra string
	if in.BrowserControl {
		port, err := t.fleet.EnableBrowserControl(ctx, d.Name)
		if err != nil {
			// Callers parse this text: it matches /browser control failed/ and
			// splits at "): " to get the cause. Keep both when rewording.
			advice := "delete it or use it without"
			if errors.Is(err, fleet.ErrBrowserNotRestored) {
				advice = "delete it: its normal browser could not be restarted"
			}
			return nil, nil, fmt.Errorf("created desktop %q, but browser control failed (%s): %w", d.Name, advice, err)
		}
		extra = fmt.Sprintf("\nbrowser control: %s (send the header Host: 127.0.0.1:9222; it ends if the desktop is stopped and started)", bidiURL(port))
	}
	note := fmt.Sprintf("created desktop %q (%s) in %s", d.Name, d.OS, time.Since(start).Round(10*time.Millisecond))
	if d.Title != "" {
		note += fmt.Sprintf(", titled %q", d.Title)
	}
	return t.withScreenshot(ctx, d.Name, nil, 0, note+extra)
}

func (t *tools) editDesktop(ctx context.Context, _ *mcp.CallToolRequest, in editIn) (*mcp.CallToolResult, any, error) {
	d, err := t.fleet.Edit(ctx, in.Desktop, fleet.EditOptions{Title: in.Title, Description: in.Description})
	if err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("edited desktop %q: %s", d.Name, details(d))}}}, nil, nil
}

// details describes a desktop's title and description, such as `title "Shop", no description`.
func details(d fleet.Desktop) string {
	title, description := "no title", "no description"
	if d.Title != "" {
		title = "title " + strconv.Quote(d.Title)
	}
	if d.Description != "" {
		description = "description " + strconv.Quote(d.Description)
	}
	return title + ", " + description
}

func bidiURL(port int) string { return fmt.Sprintf("ws://127.0.0.1:%d/session", port) }

func (t *tools) deleteDesktop(ctx context.Context, _ *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
	if err := t.fleet.Delete(ctx, in.Name); err != nil {
		return nil, nil, err
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("deleted desktop %q", in.Name)}}}, nil, nil
}

func (t *tools) pauseDesktop(ctx context.Context, _ *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
	how, err := t.fleet.Sleep(ctx, in.Name)
	if err != nil {
		return nil, nil, err
	}
	msg := fmt.Sprintf("paused desktop %q", in.Name)
	if how == "stopped" {
		msg = fmt.Sprintf("stopped desktop %q instead of pausing it (%s): its files are kept but open windows were closed; the next action starts it again", in.Name, t.fleet.PauseUnsupported)
	}
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: msg}}}, nil, nil
}

func (t *tools) fleetStatus(ctx context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, fleet.Capacity, error) {
	c, err := t.fleet.Capacity(ctx)
	return nil, c, err
}

func (t *tools) startDesktop(ctx context.Context, req *mcp.CallToolRequest, in nameIn) (*mcp.CallToolResult, any, error) {
	ctx, stop := withProgress(ctx, req)
	defer stop()
	start := time.Now()
	if err := t.fleet.Start(ctx, in.Name); err != nil {
		return nil, nil, err
	}
	note := fmt.Sprintf("started desktop %q in %s", in.Name, time.Since(start).Round(10*time.Millisecond))
	return t.withScreenshot(ctx, in.Name, nil, 0, note)
}
