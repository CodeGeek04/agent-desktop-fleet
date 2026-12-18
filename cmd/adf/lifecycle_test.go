package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet/fleettest"
)

func TestOSFlagHelpListsTheCatalog(t *testing.T) {
	h := osFlagHelp()
	for _, want := range []string{"debian", "ubuntu", "adf os"} {
		if !strings.Contains(h, want) {
			t.Errorf("osFlagHelp() = %q, want it to mention %q", h, want)
		}
	}
}

func TestCreateRefusesAnUnknownOS(t *testing.T) {
	rt := fleettest.New()
	a := &app{fleet: fleet.NewManager(rt, nil), activity: &events{}}
	var create = findCommand(t, lifecycleCommands(a), "create")
	var out bytes.Buffer
	create.SetOut(&out)
	create.SetErr(&out)
	create.SetArgs([]string{"x", "--os", "windows"})
	err := create.ExecuteContext(context.Background())
	if !errors.Is(err, fleet.ErrUnknownOS) || !strings.Contains(err.Error(), "debian, ubuntu") {
		t.Fatalf("err = %v, want ErrUnknownOS listing the catalog", err)
	}
	if len(rt.Machines) != 0 {
		t.Fatalf("machines = %v, want none", rt.Machines)
	}
}

func TestCreateRefusesATemplateName(t *testing.T) {
	a := &app{fleet: fleet.NewManager(fleettest.New(), nil)}
	create := findCommand(t, lifecycleCommands(a), "create")
	create.SetOut(&bytes.Buffer{})
	create.SetErr(&bytes.Buffer{})
	create.SetArgs([]string{"template-ubuntu"})
	if err := create.ExecuteContext(context.Background()); !errors.Is(err, fleet.ErrInvalidName) {
		t.Fatalf("err = %v, want ErrInvalidName", err)
	}
}

func findCommand(t *testing.T, cmds []*cobra.Command, name string) *cobra.Command {
	t.Helper()
	for _, c := range cmds {
		if c.Name() == name {
			return c
		}
	}
	t.Fatalf("no command %q", name)
	return nil
}
