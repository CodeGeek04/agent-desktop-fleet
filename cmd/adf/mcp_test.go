package main

import (
	"strings"
	"testing"
)

func TestIsolatedMCPRejectsHTTP(t *testing.T) {
	root := newRootCmd()
	root.SetArgs([]string{"mcp", "--isolated", "--http", "127.0.0.1:0"})
	err := root.Execute()
	if err == nil || !strings.Contains(err.Error(), "--isolated requires stdio") {
		t.Fatalf("expected isolated MCP to reject HTTP, got %v", err)
	}
}
