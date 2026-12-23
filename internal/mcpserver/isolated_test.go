package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
)

func TestIsolatedConnectionsOwnOneDesktopEach(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	rt := desktopRuntime()
	manager := fleet.NewManager(rt, nil)
	rec := &memRecorder{}
	first, closeFirst := connectIsolated(t, ctx, manager, rec)
	second, closeSecond := connectIsolated(t, ctx, manager, rec)

	list, err := first.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	want := []string{"click", "create_desktop", "cursor_position", "drag", "move_mouse", "press_key", "screenshot", "scroll", "type_text"}
	if !slices.Equal(names, want) {
		t.Fatalf("isolated tools = %v, want %v", names, want)
	}

	a := createIsolatedForTest(t, first)
	b := createIsolatedForTest(t, second)
	if a == b || a == "a" || b == "a" || createIsolatedForTest(t, first) != a {
		t.Fatalf("desktop allocation was not distinct and idempotent: first=%q second=%q", a, b)
	}

	beforeCalls, beforeActivity := rt.Calls(), rec.all()
	for _, denied := range []struct {
		client *mcp.ClientSession
		tool   string
		args   map[string]any
	}{
		{first, "screenshot", map[string]any{"desktop": b}},
		{second, "press_key", map[string]any{"desktop": a, "keys": "Return"}},
		{first, "cursor_position", map[string]any{"desktop": "a"}},
	} {
		res := call(t, denied.client, denied.tool, denied.args)
		if !res.IsError || !strings.Contains(text(res), "desktop is not assigned") {
			t.Fatalf("%s: expected denial, got %s", denied.tool, text(res))
		}
	}
	if !slices.Equal(rt.Calls(), beforeCalls) || len(rec.all()) != len(beforeActivity) {
		t.Fatal("a denied action reached the runtime or console activity log")
	}

	closeFirst()
	res := call(t, second, "screenshot", map[string]any{"desktop": b})
	if res.IsError || len(images(res)) != 1 {
		t.Fatalf("the surviving desktop became unusable: %s", text(res))
	}
	closeSecond()
	desktops, err := manager.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(desktops) != 1 || desktops[0].Name != "a" {
		t.Fatalf("after disconnect, desktops = %+v, want only original desktop a", desktops)
	}
}

func connectIsolated(t *testing.T, ctx context.Context, manager *fleet.Manager, rec *memRecorder) (*mcp.ClientSession, func()) {
	t.Helper()
	st, ct := mcp.NewInMemoryTransports()
	done := make(chan error, 1)
	go func() { done <- RunIsolated(ctx, manager, Options{Version: "test", Activity: rec}, st) }()
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "0"}, nil)
	cs, err := client.Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	closeClient := func() {
		t.Helper()
		if closed {
			return
		}
		closed = true
		if err := cs.Close(); err != nil {
			t.Errorf("close client: %v", err)
		}
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("isolated server: %v", err)
			}
		case <-ctx.Done():
			t.Error("timed out waiting for isolated server cleanup")
		}
	}
	t.Cleanup(closeClient)
	return cs, closeClient
}

func createIsolatedForTest(t *testing.T, cs *mcp.ClientSession) string {
	t.Helper()
	res := call(t, cs, "create_desktop", map[string]any{})
	var out isolatedDesktopOut
	if res.IsError || res.StructuredContent == nil {
		t.Fatalf("create_desktop: %s", text(res))
	}
	data, err := json.Marshal(res.StructuredContent)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &out); err != nil || out.Desktop == "" {
		t.Fatalf("unexpected desktop result: %s (%v)", data, err)
	}
	return out.Desktop
}
