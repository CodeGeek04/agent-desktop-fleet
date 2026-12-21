package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/activity"
)

// activityLog returns the shared activity log, or nil when no config directory exists.
func activityLog() *activity.Log {
	p, err := activity.DefaultPath()
	if err != nil {
		return nil
	}
	return &activity.Log{Path: p}
}

// record runs fn, an adf command's work on one desktop, and writes it to the activity log
// with source "cli". The console then shows what terminal commands did, and the idle pauser
// counts them as use. Recording never changes fn's result.
func (a *app) record(desktop, action, detail string, fn func() error) error {
	return a.recordTo(&desktop, action, detail, fn)
}

// recordTo is record for work that may pick its desktop, such as a create without a name: the
// event names *desktop as it is once fn returns.
func (a *app) recordTo(desktop *string, action, detail string, fn func() error) error {
	start := time.Now()
	err := fn()
	if a.activity == nil {
		return err
	}
	e := activity.Event{Time: start, Desktop: *desktop, Source: activity.SourceCLI, Action: action, Detail: detail,
		OK: err == nil, DurationMS: time.Since(start).Milliseconds()}
	if err != nil {
		e.Error = err.Error()
	}
	a.activity.Record(e)
	return err
}

// The details below match what adf mcp records for the same actions.

func pointDetail(x, y int) string { return fmt.Sprintf("(%d, %d)", x, y) }

// typedDetail records only the length: typed text can be a password.
func typedDetail(text string) string { return fmt.Sprintf("%d characters", len([]rune(text))) }

func commandDetail(argv []string) string {
	r := []rune(strings.Join(argv, " "))
	if len(r) > 80 {
		return string(r[:80]) + "..."
	}
	return string(r)
}
