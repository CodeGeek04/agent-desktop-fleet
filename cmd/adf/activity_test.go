package main

import (
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
)

type events struct {
	mu   sync.Mutex
	list []activity.Event
}

func (e *events) Record(ev activity.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.list = append(e.list, ev)
}

func TestRecordWritesOneCLIEventPerCommand(t *testing.T) {
	got := &events{}
	a := &app{activity: got}
	if err := a.record("shop", "click", "(1, 2)", func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("boom")
	if err := a.record("shop", "press_key", "ctrl+l", func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want the command's own error", err)
	}
	if len(got.list) != 2 {
		t.Fatalf("got %d events, want 2", len(got.list))
	}
	ok, failed := got.list[0], got.list[1]
	if ok.Source != activity.SourceCLI || ok.Desktop != "shop" || ok.Action != "click" || ok.Detail != "(1, 2)" || !ok.OK || ok.Time.IsZero() {
		t.Fatalf("first event = %+v", ok)
	}
	if failed.OK || failed.Error != "boom" || failed.Action != "press_key" {
		t.Fatalf("second event = %+v", failed)
	}
}

func TestRecordWithoutALogStillRuns(t *testing.T) {
	ran := false
	if err := (&app{}).record("shop", "click", "", func() error { ran = true; return nil }); err != nil || !ran {
		t.Fatalf("ran=%v err=%v", ran, err)
	}
}

func TestDetailsMatchMCP(t *testing.T) {
	if got := typedDetail("hunter2 ü"); got != "9 characters" {
		t.Errorf("typedDetail = %q", got)
	}
	if got := commandDetail([]string{"ls", "-la"}); got != "ls -la" {
		t.Errorf("commandDetail = %q", got)
	}
	long := commandDetail([]string{strings.Repeat("x", 100)})
	if len([]rune(long)) != 83 || !strings.HasSuffix(long, "...") {
		t.Errorf("long command detail = %q", long)
	}
}

func TestCheckpointPaths(t *testing.T) {
	if _, err := checkpointPath("shop.tar"); err == nil {
		t.Error("a name without .checkpoint must be refused")
	}
	p, err := checkpointPath("shop.checkpoint")
	if err != nil || !strings.HasPrefix(p, "/") || !strings.HasSuffix(p, "/shop.checkpoint") {
		t.Errorf("checkpointPath = %q, %v; want an absolute path", p, err)
	}
	for in, want := range map[string]string{"/a/shop.checkpoint": "shop", "shop-2.checkpoint/": "shop-2", "x.checkpoint": "x"} {
		if got := nameFromCheckpoint(in); got != want {
			t.Errorf("nameFromCheckpoint(%q) = %q, want %q", in, got, want)
		}
	}
}
