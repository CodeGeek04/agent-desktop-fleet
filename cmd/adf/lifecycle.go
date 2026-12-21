package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/CodeGeek04/agent-desktop-fleet/internal/fleet"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/image"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/runner"
	"github.com/CodeGeek04/agent-desktop-fleet/internal/smolvm"
)

func lifecycleCommands(a *app) []*cobra.Command {
	doctor := &cobra.Command{
		Use:   "doctor",
		Short: "Check that this computer can run desktops",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			out := cmd.OutOrStdout()
			healthy := true
			if bin, err := findSmolvm(a.smolvmPath); err != nil {
				fmt.Fprintln(out, "FAIL smolvm:", err)
				healthy = false
			} else if v, err := smolvm.New(bin, runner.Exec{}).Version(cmd.Context()); err != nil {
				fmt.Fprintln(out, "FAIL smolvm:", err)
				healthy = false
			} else if pv, ok := parseSmolvmVersion(v); ok && olderThan(pv, minSmolvm) {
				fmt.Fprintf(out, "warn smolvm: %s (%s) is older than %d.%d; pausing on Linux needs it. Upgrade with: %s\n",
					v, bin, minSmolvm[0], minSmolvm[1], upgradeSmolvm)
			} else {
				fmt.Fprintf(out, "ok   smolvm: %s (%s)\n", v, bin)
			}
			if err := checkVirtualization(); err != nil {
				fmt.Fprintln(out, "FAIL virtualization:", err)
				healthy = false
			} else {
				fmt.Fprintln(out, "ok   hardware virtualization")
			}
			if !healthy {
				return errors.New("doctor found problems")
			}
			return nil
		},
	}

	var initOS string
	initCmd := &cobra.Command{
		Use:   "init",
		Short: "Build and warm a desktop template (the first run takes a few minutes)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := fleet.LookupOS(initOS)
			if err != nil {
				return err
			}
			if err := a.setup(); err != nil {
				return err
			}
			start := time.Now()
			if err := a.fleet.EnsureTemplate(cmd.Context(), o.Name); err != nil {
				return err
			}
			if err := a.fleet.WarmTemplate(cmd.Context(), o.Name); err != nil {
				return err
			}
			hint := "adf create NAME"
			if o.Name != image.Default {
				hint += " --os " + o.Name
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s template ready in %s; create desktops with '%s'\n",
				o.Name, time.Since(start).Round(100*time.Millisecond), hint)
			return nil
		},
	}
	initCmd.Flags().StringVar(&initOS, "os", image.Default, osFlagHelp())

	var createOS, createTitle, createDescription string
	create := &cobra.Command{
		Use:   "create [NAME...]",
		Short: "Create running desktops branched from a warm template",
		Long: `Create running desktops branched from a warm template. Each NAME is a desktop's ID: 1 to 40
lowercase letters, digits or dashes, used by every other command. With no NAME, one desktop
is created with an automatic ID such as d-7f3a2c1b, which is printed.

--title and --description are free text for people (the console shows them); titles may
repeat. Change them later with adf edit.

The first desktop of an OS builds that OS's template, which takes a few minutes; adf init
--os NAME does it ahead of time.`,
		Example: `  adf create a b                         # two Debian desktops with Firefox
  adf create shop --os ubuntu            # an Ubuntu desktop with Google Chrome
  adf create --title "Checkout, user 2"  # one desktop with an automatic ID`,
		RunE: func(cmd *cobra.Command, args []string) error {
			o, err := fleet.LookupOS(createOS)
			if err != nil {
				return err
			}
			opts, err := fleet.CreateOptions{OS: o.Name, Title: createTitle, Description: createDescription}.Validate()
			if err != nil {
				return err
			}
			if len(args) == 0 {
				args = []string{""} // one desktop with an automatic ID
			}
			if err := a.setup(); err != nil {
				return err
			}
			ensured := false
			for _, name := range args {
				start := time.Now()
				id := name
				err := a.recordTo(&id, "create_desktop", o.Name, func() error {
					if name != "" {
						if err := fleet.ValidateNewName(name); err != nil {
							return err
						}
					}
					if !ensured {
						if err := a.fleet.EnsureTemplate(cmd.Context(), o.Name); err != nil {
							return err
						}
						ensured = true
					}
					opts.Name = name
					d, err := a.fleet.CreateDesktop(cmd.Context(), opts)
					if err == nil {
						id = d.Name
					}
					return err
				})
				if err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "created %s (%s) in %s%s\n", id, o.Name, time.Since(start).Round(10*time.Millisecond), titled(opts.Title))
			}
			return nil
		},
	}
	create.Flags().StringVar(&createOS, "os", image.Default, osFlagHelp())
	create.Flags().StringVar(&createTitle, "title", "", fmt.Sprintf("what the desktops are for, shown in the console (one line, at most %d characters)", fleet.MaxTitle))
	create.Flags().StringVar(&createDescription, "description", "", fmt.Sprintf("more detail for people (one line, at most %d characters)", fleet.MaxDescription))

	ls := &cobra.Command{
		Use:   "ls",
		Short: "List desktops",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			ds, err := a.fleet.List(cmd.Context())
			if err != nil {
				return err
			}
			// Every row ends its OS cell with a tab, so a row without a title still lines up: tabwriter
			// only aligns cells that end in a tab. The padding left after an empty title is trimmed.
			var table strings.Builder
			w := tabwriter.NewWriter(&table, 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "NAME\tSTATE\tOS\tTITLE")
			for _, d := range ds {
				// The title goes last: it may hold spaces, and the columns before it keep their place.
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", d.Name, d.State, d.OS, cell(d.Title, 40))
			}
			if err := w.Flush(); err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			for _, line := range strings.SplitAfter(table.String(), "\n") {
				if line != "" {
					fmt.Fprintln(out, strings.TrimRight(line, " \n"))
				}
			}
			return nil
		},
	}

	var editTitle, editDescription string
	edit := &cobra.Command{
		Use:   "edit NAME",
		Short: "Change or remove a desktop's title and description",
		Long: `Change or remove a desktop's title and description, which the console shows. It works in
any state and does not wake a paused or stopped desktop. An empty value removes it; a flag
left out keeps what the desktop has. The desktop's ID (NAME) never changes.`,
		Example: `  adf edit shop --title "Checkout, user 2"
  adf edit shop --description ""   # remove the description`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			var e fleet.EditOptions
			if cmd.Flags().Changed("title") {
				e.Title = &editTitle
			}
			if cmd.Flags().Changed("description") {
				e.Description = &editDescription
			}
			// Check the text before touching smolvm, as the fleet does.
			if e.Title == nil && e.Description == nil {
				return fmt.Errorf("%w (pass --title, --description or both)", fleet.ErrNoChange)
			}
			if e.Title != nil {
				if _, err := fleet.CleanTitle(*e.Title); err != nil {
					return err
				}
			}
			if e.Description != nil {
				if _, err := fleet.CleanDescription(*e.Description); err != nil {
					return err
				}
			}
			if err := a.setup(); err != nil {
				return err
			}
			var d fleet.Desktop
			if err := a.record(name, "edit_desktop", e.Summary(), func() (err error) {
				d, err = a.fleet.Edit(cmd.Context(), name, e)
				return err
			}); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "edited %s: %s\n", d.Name, detailsText(d))
			return nil
		},
	}
	edit.Flags().StringVar(&editTitle, "title", "", fmt.Sprintf("new title (one line, at most %d characters); empty removes it", fleet.MaxTitle))
	edit.Flags().StringVar(&editDescription, "description", "", fmt.Sprintf("new description (one line, at most %d characters); empty removes it", fleet.MaxDescription))

	stop := &cobra.Command{
		Use:   "stop NAME...",
		Short: "Stop desktops",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			for _, name := range args {
				if err := a.record(name, "stop_desktop", "", func() error { return a.fleet.Stop(cmd.Context(), name) }); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "stopped", name)
			}
			return nil
		},
	}

	start := &cobra.Command{
		Use:   "start NAME...",
		Short: "Start stopped desktops",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			for _, name := range args {
				begin := time.Now()
				if err := a.record(name, "start_desktop", "", func() error { return a.fleet.Start(cmd.Context(), name) }); err != nil {
					return err
				}
				fmt.Fprintf(cmd.OutOrStdout(), "started %s in %s\n", name, time.Since(begin).Round(10*time.Millisecond))
			}
			return nil
		},
	}

	pause := &cobra.Command{
		Use:   "pause NAME...",
		Short: "Pause desktops: free their memory and keep everything; any action resumes them",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			for _, name := range args {
				var how string
				err := a.record(name, "pause_desktop", "", func() (err error) {
					how, err = a.fleet.Sleep(cmd.Context(), name)
					return err
				})
				if err != nil {
					return err
				}
				if how == "stopped" {
					fmt.Fprintf(cmd.OutOrStdout(), "stopped %s (pausing is not available here: %s)\n", name, a.fleet.PauseUnsupported)
					continue
				}
				fmt.Fprintln(cmd.OutOrStdout(), "paused", name)
			}
			return nil
		},
	}

	status := &cobra.Command{
		Use:   "status",
		Short: "Show this computer's room for desktops and the limits in force",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			c, err := a.fleet.Capacity(cmd.Context())
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if c.HostKnown {
				fmt.Fprintf(out, "Memory: %s of %s available, %d CPUs, load %.1f\n",
					fleet.HumanBytes(c.Host.AvailableMemBytes), fleet.HumanBytes(c.Host.TotalMemBytes), c.Host.CPUs, c.Host.Load1)
			}
			fmt.Fprintf(out, "Desktops: %d running, %d paused, %d stopped\n", c.Running, c.Paused, c.Stopped)
			parts := make([]string, 0, len(c.Templates))
			for _, t := range c.Templates {
				parts = append(parts, t.OS+" "+t.State)
			}
			fmt.Fprintf(out, "Templates: %s\n", strings.Join(parts, ", "))
			runCap := "no cap on running desktops"
			if c.Limits.MaxRunning > 0 {
				runCap = fmt.Sprintf("at most %d running", c.Limits.MaxRunning)
			}
			fmt.Fprintf(out, "Limits: %s kept for this computer, %s per desktop, %s\n",
				fleet.HumanBytes(c.Limits.ReserveBytes), fleet.HumanBytes(c.Limits.DesktopBytes), runCap)
			if c.MoreThatFit >= 0 {
				fmt.Fprintf(out, "Room for about %d more desktops\n", c.MoreThatFit)
			}
			idle, idleErr := idleFromEnv()
			hasIdle := idleErr == nil && idle > 0
			if a.fleet.PauseUnsupported != "" {
				fmt.Fprintf(out, "Pausing is not available here (%s), so idle desktops keep running\n", a.fleet.PauseUnsupported)
			} else if hasIdle {
				fmt.Fprintf(out, "Idle desktops pause after %s (ADF_IDLE_PAUSE)\n", humanDuration(idle))
			}
			if hasIdle {
				fmt.Fprintf(out, "Templates other than %s stop after %s without a new desktop (ADF_IDLE_PAUSE)\n", image.Default, humanDuration(idle))
			}
			return nil
		},
	}

	rm := &cobra.Command{
		Use:   "rm NAME...",
		Short: "Stop and delete desktops",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.setup(); err != nil {
				return err
			}
			for _, name := range args {
				if err := a.record(name, "delete_desktop", "", func() error { return a.fleet.Delete(cmd.Context(), name) }); err != nil {
					return err
				}
				fmt.Fprintln(cmd.OutOrStdout(), "removed", name)
			}
			return nil
		},
	}

	osCmd := &cobra.Command{
		Use:   "os",
		Short: "List the desktop environments adf can create (choose one with --os)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The catalog is static, so it prints even when smolvm cannot be listed.
			var ts []fleet.TemplateStatus
			err := a.setup()
			if err == nil {
				ts, err = a.fleet.Templates(cmd.Context())
			}
			if err != nil {
				fmt.Fprintf(cmd.ErrOrStderr(), "adf: cannot read template states: %v\n", err)
			}
			state := map[string]string{}
			for _, t := range ts {
				state[t.OS] = t.State
			}
			w := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(w, "OS\tDESKTOP\tTEMPLATE")
			for _, o := range image.Catalog {
				name := o.Name
				if name == image.Default {
					name += " (default)"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\n", name, o.Summary, templateState(err, state[o.Name]))
			}
			return w.Flush()
		},
	}

	return []*cobra.Command{doctor, initCmd, status, osCmd, create, ls, edit, start, pause, stop, rm}
}

// osFlagHelp is the help text of every --os flag.
func osFlagHelp() string {
	return "desktop environment: " + strings.Join(image.Names(), ", ") + " (adf os describes them)"
}

// templateState is the TEMPLATE column: unknown when the states could not be read.
func templateState(readErr error, state string) string {
	if readErr != nil {
		return "unknown"
	}
	return state
}

// titled is `, titled "T"` for a desktop with a title, and nothing without one.
func titled(title string) string {
	if title == "" {
		return ""
	}
	return fmt.Sprintf(", titled %q", title)
}

// detailsText describes a desktop's title and description, such as `title "Shop", no description`.
func detailsText(d fleet.Desktop) string {
	title, description := "no title", "no description"
	if d.Title != "" {
		title = "title " + strconv.Quote(d.Title)
	}
	if d.Description != "" {
		description = "description " + strconv.Quote(d.Description)
	}
	return title + ", " + description
}

// cell fits free text into a table cell: characters a title may not hold, which smolvm labels
// set by hand could, become spaces, and text longer than limit characters is cut with "...".
func cell(s string, limit int) string {
	s = strings.Map(func(r rune) rune {
		if fleet.RefusedInText(r) {
			return ' '
		}
		return r
	}, s)
	if r := []rune(s); len(r) > limit {
		s = strings.TrimSpace(string(r[:limit-3])) + "..."
	}
	return s
}
