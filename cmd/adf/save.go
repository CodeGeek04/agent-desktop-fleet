package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
)

const checkpointExt = ".checkpoint"

// checkpointPath makes p absolute and checks the extension smolvm requires.
func checkpointPath(p string) (string, error) {
	if !strings.HasSuffix(p, checkpointExt) {
		return "", fmt.Errorf("%q: a saved desktop's name must end in %s", p, checkpointExt)
	}
	return filepath.Abs(p)
}

// nameFromCheckpoint turns /path/to/shop.checkpoint into "shop".
func nameFromCheckpoint(p string) string {
	return strings.TrimSuffix(filepath.Base(filepath.Clean(p)), checkpointExt)
}

func saveCommands(a *app) []*cobra.Command {
	var output, store string
	save := &cobra.Command{
		Use:   "save NAME",
		Short: "Save a copy of a desktop, memory and open windows included, to restore here or on another computer",
		Long: `Save a copy of a desktop, memory and open windows included, to a file. 'adf restore'
continues it where it was saved, on this computer or another one with the same CPU type
(a copy from an Apple silicon Mac also restores on arm64 Linux). A running desktop pauses for
about half a second; a paused or stopped one is woken for the save and put back as it was.

Copies of desktops share most of their contents. With --store DIR, each copy reuses what is
already in DIR, so after the first one a copy costs only its differences, and the copy is a
directory (on the same filesystem as DIR) instead of a file.`,
		Example: `  adf save shop                         # writes shop.checkpoint here
  adf save shop -o ~/saved/shop.checkpoint
  adf save shop --store ~/saved -o ~/saved/shop.checkpoint
  adf rm shop                           # nothing left running; the copy is on disk
  adf restore ~/saved/shop.checkpoint   # later, here or on another computer`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			out := output
			if out == "" {
				out = name + checkpointExt
			}
			path, err := checkpointPath(out)
			if err != nil {
				return err
			}
			storeDir := ""
			if store != "" {
				if storeDir, err = filepath.Abs(store); err != nil {
					return err
				}
			}
			if err := a.setup(); err != nil {
				return err
			}
			begin := time.Now()
			if err := a.record(name, "save_desktop", path, func() error {
				return a.fleet.Save(cmd.Context(), name, path, storeDir)
			}); err != nil {
				return err
			}
			size := ""
			if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
				size = " (" + fleet.HumanBytes(fi.Size()) + ")"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "saved %s to %s%s in %s\n", name, path, size, time.Since(begin).Round(10*time.Millisecond))
			return nil
		},
	}
	save.Flags().StringVarP(&output, "output", "o", "", "where to save it, ending in "+checkpointExt+" (default NAME"+checkpointExt+")")
	save.Flags().StringVar(&store, "store", "", "directory of earlier copies to reuse, so this copy stores only its differences")

	var as string
	restore := &cobra.Command{
		Use:   "restore FILE",
		Short: "Create a desktop from a saved copy and continue it where it was saved",
		Long: `Create a desktop from a saved copy and continue it where it was saved, with its OS, title
and description. The new desktop's ID is --name if given, otherwise the file name without
` + checkpointExt + `; when that is not a valid ID or a desktop already has it (a second copy), adf
picks an ID such as d-7f3a2c1b and prints it.`,
		Example: `  adf restore shop.checkpoint               # creates desktop "shop"
  adf restore shop.checkpoint --name shop-2  # a second desktop from the same copy`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path, err := checkpointPath(args[0])
			if err != nil {
				return err
			}
			if _, err := os.Stat(path); err != nil {
				return err
			}
			name := as
			if name != "" {
				if err := fleet.ValidateNewName(name); err != nil {
					return err
				}
			}
			if err := a.setup(); err != nil {
				return err
			}
			if name == "" {
				if name, err = a.freeFileName(cmd.Context(), nameFromCheckpoint(path)); err != nil {
					return err
				}
			}
			begin := time.Now()
			var d fleet.Desktop
			fromFile := as == "" && name != ""
			if err := a.recordTo(&name, "restore_desktop", path, func() (err error) {
				d, err = a.fleet.Restore(cmd.Context(), path, name)
				if fromFile && errors.Is(err, fleet.ErrExists) {
					// A machine that is not a desktop, or one made since the check, has the
					// file's name: it was only a default, so take an automatic ID instead.
					d, err = a.fleet.Restore(cmd.Context(), path, "")
				}
				if err == nil {
					name = d.Name
				}
				return err
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "restored %s (%s) from %s in %s%s\n", name, d.OS, path, time.Since(begin).Round(10*time.Millisecond), titled(d.Title))
			return nil
		},
	}
	restore.Flags().StringVar(&as, "name", "", "ID of the new desktop (default: the file name without "+checkpointExt+", or an automatic ID when that is taken or not a valid ID)")

	return []*cobra.Command{save, restore}
}

// freeFileName returns name when it is a valid ID that no desktop has, and "" (an automatic ID)
// otherwise.
func (a *app) freeFileName(ctx context.Context, name string) (string, error) {
	if fleet.ValidateNewName(name) != nil {
		return "", nil
	}
	ds, err := a.fleet.List(ctx)
	if err != nil {
		return "", err
	}
	for _, d := range ds {
		if d.Name == name {
			return "", nil
		}
	}
	return name, nil
}
