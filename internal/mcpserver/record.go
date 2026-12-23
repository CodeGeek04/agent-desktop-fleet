package mcpserver

import (
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
)

// recorded wraps a tool handler so each call is written to the activity log.
func recorded[In, Out any](t *tools, action string, desktop func(In) string, detail func(In) string, h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return recordedUnless(t, action, desktop, detail, nil, h)
}

// quietInterval is the least time between quiet marks for one desktop in this process.
var quietInterval = 30 * time.Second

// quietMark reports whether a quiet call on desktop should leave its activity mark now, and
// remembers the time if so. Quiet calls can come once a second; the mark only has to be fresh
// enough for the idle pauser, so one every quietInterval is plenty.
func (t *tools) quietMark(desktop string, now time.Time) bool {
	t.quietMu.Lock()
	defer t.quietMu.Unlock()
	if last, ok := t.quietAt[desktop]; ok && now.Sub(last) < quietInterval {
		return false
	}
	if t.quietAt == nil {
		t.quietAt = map[string]time.Time{}
	}
	t.quietAt[desktop] = now
	return true
}

// recordedUnless is recorded, except that a call for which quiet returns true is not shown in
// the activity feed. It leaves a bare event marked Quiet (no detail, no error text), at most
// one per desktop every quietInterval: activity.LastActive counts it, so the idle pauser sees
// the desktop is in use, and feeds for people skip it. A nil quiet records every call.
func recordedUnless[In, Out any](t *tools, action string, desktop func(In) string, detail func(In) string, quiet func(In) bool, h mcp.ToolHandlerFor[In, Out]) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		start := time.Now()
		var picked string
		res, out, err := h(context.WithValue(ctx, activityDesktopKey{}, &picked), req, in)
		if t.opts.Activity == nil {
			return res, out, err
		}
		name := desktop(in)
		if picked != "" {
			name = picked
		}
		if t.isolated != nil && t.isolated.name != name {
			return res, out, err // another desktop's name: keep denied calls out of the console feed
		}
		e := activity.Event{Time: start, Desktop: name, Source: activity.SourceAgent, Action: action,
			OK: err == nil, DurationMS: time.Since(start).Milliseconds()}
		if quiet != nil && quiet(in) {
			if !t.quietMark(e.Desktop, start) {
				return res, out, err
			}
			e.Quiet = true
			t.opts.Activity.Record(e)
			return res, out, err
		}
		if detail != nil {
			e.Detail = detail(in)
		}
		if err != nil {
			e.Error = err.Error()
		}
		t.opts.Activity.Record(e)
		return res, out, err
	}
}

type activityDesktopKey struct{}

// setActivityDesktop tells the activity log which desktop a call acted on when its input does
// not say, such as create_desktop without a name. It does nothing outside a recorded call.
func setActivityDesktop(ctx context.Context, name string) {
	if p, ok := ctx.Value(activityDesktopKey{}).(*string); ok {
		*p = name
	}
}

func point(x, y int) string { return fmt.Sprintf("(%d, %d)", x, y) }

func nameOf(in nameIn) string { return in.Name }

func quietScreenshot(in screenshotIn) bool { return in.Quiet }

func createName(in createIn) string { return in.Name }

func editName(in editIn) string { return in.Desktop }

func editDetail(in editIn) string {
	return fleet.EditOptions{Title: in.Title, Description: in.Description}.Summary()
}

// createDetail records the desktop's catalog entry, and browser control when it was asked for.
func createDetail(in createIn) string {
	d := in.OS
	if d == "" {
		d = image.Default
	}
	if in.BrowserControl {
		d += ", browser control"
	}
	return d
}

func screenshotDetail(in screenshotIn) string {
	if in.WaitSeconds > 0 {
		return fmt.Sprintf("after %gs", in.WaitSeconds)
	}
	return ""
}

func clickDetail(in clickIn) string {
	d := point(in.X, in.Y)
	if in.Button != "" && in.Button != "left" {
		d += " " + in.Button
	}
	if in.Double {
		d += " double"
	}
	return d
}

func dragDetail(in dragIn) string { return point(in.FromX, in.FromY) + " to " + point(in.ToX, in.ToY) }

func scrollDetail(in scrollIn) string {
	dir, amount := scrollDefaults(in)
	return fmt.Sprintf("%s %d at %s", dir, amount, point(in.X, in.Y))
}

// typeDetail records only the length: typed text can be a password.
func typeDetail(in typeIn) string { return fmt.Sprintf("%d characters", len([]rune(in.Text))) }

func commandDetail(in commandIn) string {
	r := []rune(in.Command)
	if len(r) > 80 {
		return string(r[:80]) + "..."
	}
	return in.Command
}
