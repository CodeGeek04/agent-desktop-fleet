//go:build integration

package integration

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

func TestMCPIsolatedOverStdio(t *testing.T) {
	smol := smolvmBin(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	bin := filepath.Join(t.TempDir(), "adf")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, "../../cmd/adf").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	if out, err := exec.CommandContext(ctx, bin, "--smolvm", smol, "init").CombinedOutput(); err != nil {
		t.Fatalf("init: %v\n%s", err, out)
	}

	connect := func() *mcp.ClientSession {
		t.Helper()
		cmd := exec.Command(bin, "--smolvm", smol, "mcp", "--isolated")
		cmd.Stderr = os.Stderr
		client := mcp.NewClient(&mcp.Implementation{Name: "it", Version: "0"}, nil)
		cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd, TerminateDuration: 20 * time.Second}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cs.Close() })
		return cs
	}
	call := func(cs *mcp.ClientSession, tool string, args map[string]any, wantDenied bool) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError != wantDenied {
			t.Fatalf("%s (want denied=%v): %v %+v", tool, wantDenied, err, res)
		}
		return res
	}
	create := func(cs *mcp.ClientSession) string {
		t.Helper()
		start := time.Now()
		res := call(cs, "create_desktop", map[string]any{}, false)
		out, _ := res.StructuredContent.(map[string]any)
		name, _ := out["desktop"].(string)
		if name == "" {
			t.Fatalf("expected a desktop name, got %+v", res.StructuredContent)
		}
		t.Logf("create_desktop took %s", time.Since(start))
		return name
	}

	first, second := connect(), connect()
	a, b := create(first), create(second)
	if a == b {
		t.Fatal("two isolated processes allocated the same desktop")
	}
	call(first, "screenshot", map[string]any{"desktop": b}, true)
	call(second, "press_key", map[string]any{"desktop": a, "keys": "Return"}, true)

	call(second, "move_mouse", map[string]any{"desktop": b, "x": 200, "y": 300, "screenshot": false}, false)
	call(first, "move_mouse", map[string]any{"desktop": a, "x": 600, "y": 400, "screenshot": false}, false)
	call(first, "press_key", map[string]any{"desktop": a, "keys": "ctrl+l", "screenshot": false}, false)
	call(first, "type_text", map[string]any{"desktop": a, "text": "about:robots", "screenshot": false}, false)
	call(first, "press_key", map[string]any{"desktop": a, "keys": "Return"}, false)
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	res := call(second, "cursor_position", map[string]any{"desktop": b}, false)
	pos, _ := res.StructuredContent.(map[string]any)
	if pos["x"] != float64(200) || pos["y"] != float64(300) {
		t.Fatalf("other connection changed the desktop pointer: %+v", pos)
	}
	manager := fleet.NewManager(smolvm.New(smol, runner.Exec{}), nil)
	desktops, err := manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var survived bool
	for _, d := range desktops {
		if d.Name == a {
			t.Fatal("disconnected desktop was not cleaned up")
		}
		survived = survived || d.Name == b
	}
	if !survived {
		t.Fatal("surviving desktop disappeared")
	}
}

// TestMCPOverStdio builds adf, runs `adf mcp` as a child process and drives a desktop through it.
func TestMCPOverStdio(t *testing.T) {
	smolvmBin(t) // skips when smolvm is missing
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	bin := filepath.Join(t.TempDir(), "adf")
	build := exec.Command("go", "build", "-o", bin, "../../cmd/adf")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}

	cmd := exec.Command(bin, "mcp")
	cmd.Stderr = os.Stderr
	client := mcp.NewClient(&mcp.Implementation{Name: "it", Version: "0"}, nil)
	cs, err := client.Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Close via Cleanup, registered before the delete cleanup below: cleanups run in
	// reverse order, so the desktop is deleted while the session is still open.
	t.Cleanup(func() { _ = cs.Close() })

	callTool := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.IsError {
			var msg []string
			for _, c := range res.Content {
				if tc, ok := c.(*mcp.TextContent); ok {
					msg = append(msg, tc.Text)
				}
			}
			t.Fatalf("%s: tool error: %s", name, strings.Join(msg, " "))
		}
		return res
	}
	firstImage := func(res *mcp.CallToolResult) []byte {
		for _, c := range res.Content {
			if ic, ok := c.(*mcp.ImageContent); ok {
				return ic.Data
			}
		}
		t.Fatal("no image in result")
		return nil
	}

	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "delete_desktop", Arguments: map[string]any{"name": "mcp-it"}})
	start := time.Now()
	created := callTool("create_desktop", map[string]any{"name": "mcp-it"})
	t.Logf("create_desktop took %s", time.Since(start))
	t.Cleanup(func() {
		_, _ = cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "delete_desktop", Arguments: map[string]any{"name": "mcp-it"}})
	})
	before := firstImage(created)

	callTool("press_key", map[string]any{"desktop": "mcp-it", "keys": "ctrl+l", "screenshot": false})
	callTool("type_text", map[string]any{"desktop": "mcp-it", "text": "about:robots", "screenshot": false})
	after := firstImage(callTool("press_key", map[string]any{"desktop": "mcp-it", "keys": "Return"}))
	if !bytes.HasPrefix(after, []byte("\x89PNG")) || bytes.Equal(before, after) {
		t.Fatal("screen did not change after navigating")
	}
	if err := os.WriteFile(filepath.Join(os.TempDir(), "adf-mcp-it.png"), after, 0o644); err != nil {
		t.Fatal(err)
	}

	cmdRes := callTool("run_command", map[string]any{"desktop": "mcp-it", "command": "echo hello-from-mcp"})
	var text string
	for _, c := range cmdRes.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text += tc.Text
		}
	}
	if !strings.Contains(text, "hello-from-mcp") || !strings.Contains(text, `"exit_code":0`) {
		t.Fatalf("run_command result: %s", text)
	}

	listed := callTool("list_desktops", map[string]any{})
	if tc, ok := listed.Content[0].(*mcp.TextContent); !ok || !strings.Contains(tc.Text, `"mcp-it"`) {
		t.Fatalf("list_desktops did not include mcp-it: %+v", listed.Content)
	}
}
