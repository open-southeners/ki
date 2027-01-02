package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/open-southeners/ki/internal/hostupdates"
)

// Test hook.
var (
	hostGeteuid = os.Geteuid
)

// staleLists is the age from which package lists are called out as old: apt
// refreshes them daily when it is set up to.
const staleLists = 7 * 24 * time.Hour

func newHostCmd(f *flags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "host",
		Short: "Inspect this server's operating system updates",
	}
	cmd.AddCommand(newHostUpdatesCmd(f), newHostAutoUpdatesCmd())
	return cmd
}

func newHostUpdatesCmd(f *flags) *cobra.Command {
	var asJSON bool
	cmd := &cobra.Command{
		Use:   "updates",
		Short: "Show pending system updates and whether a reboot is required",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var raw json.RawMessage
			if err := callOnce(cmd, f, hostupdates.MethodStatus, nil, &raw); err != nil {
				return err
			}
			if asJSON {
				return printJSON(cmd.OutOrStdout(), raw)
			}
			var st hostupdates.Status
			if err := json.Unmarshal(raw, &st); err != nil {
				return fmt.Errorf("decode result: %w", err)
			}
			return printHostUpdates(cmd.OutOrStdout(), st)
		},
	}
	addJSONFlag(cmd, &asJSON)
	return cmd
}

func newHostAutoUpdatesCmd() *cobra.Command {
	return &cobra.Command{
		Use:       "auto-updates on|off",
		Short:     "Turn automatic security updates of the system on or off (needs root)",
		ValidArgs: []string{"on", "off"},
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		Long: `Turn automatic security updates of the operating system on or off.

"on" installs unattended-upgrades if it is missing and schedules it daily
through apt's own timers, with the distribution's choice of what it may
install. "off" stops installing but keeps looking, so pending updates are still
reported. ki never reboots the server: "ki agent host updates" and the panel
tell when a reboot is required. Debian and Ubuntu only.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if hostGeteuid() != 0 {
				return fmt.Errorf("this changes the system's settings; run: sudo ki agent host auto-updates %s", args[0])
			}
			changed, err := hostupdates.New().SetAutomatic(cmd.Context(), args[0] == "on", func(step string) {
				fmt.Fprintln(cmd.ErrOrStderr(), step+"...")
			})
			if err != nil {
				return errors.Join(errors.New("automatic security updates were not turned "+args[0]), err)
			}
			already := ""
			if !changed {
				already = "already "
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Automatic security updates are %s%s.\n", already, args[0])
			return nil
		},
	}
}

// hostUpdatesSummary is the one-line state of a supported system.
func hostUpdatesSummary(st hostupdates.Status) string {
	var parts []string
	if st.Reboot != nil && st.Reboot.Required != nil && *st.Reboot.Required {
		parts = append(parts, "reboot required")
	}
	switch p := st.Packages; {
	case p == nil || p.RefreshedAt == nil:
		parts = append(parts, "pending updates unknown")
	case p.Total == 0:
		parts = append(parts, "up to date")
	default:
		parts = append(parts, fmt.Sprintf("%d pending updates (%d security)", p.Total, p.Security))
	}
	return strings.Join(parts, ", ")
}

func printHostUpdates(w io.Writer, st hostupdates.Status) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if st.OS.Name != "" {
		fmt.Fprintf(tw, "System\t%s (kernel %s)\n", st.OS.Name, st.OS.Kernel)
	}
	if !st.Supported {
		fmt.Fprintf(tw, "Updates\tnot supported: %s\n", st.Reason)
		return tw.Flush()
	}

	reboot := "unknown (nothing on this system reports it)"
	if r := st.Reboot; r != nil && r.Required != nil {
		reboot = "not required"
		if *r.Required {
			reboot = "required"
			if len(r.Packages) > 0 {
				reboot += " by " + strings.Join(r.Packages, ", ")
			}
			if r.FlaggedAt != nil {
				reboot += " (last flagged " + r.FlaggedAt.Local().Format(time.RFC1123) + ")"
			}
		}
	}
	fmt.Fprintf(tw, "Reboot\t%s\n", reboot)

	p := st.Packages
	switch {
	case p == nil:
		fmt.Fprintf(tw, "Updates\tunknown: %s\n", st.PackagesError)
	case p.RefreshedAt == nil:
		fmt.Fprintln(tw, "Updates\tunknown: the package lists were never downloaded (sudo apt-get update)")
	default:
		updates := "none pending"
		if p.Total > 0 {
			updates = fmt.Sprintf("%d pending, %d of them security updates", p.Total, p.Security)
		}
		fmt.Fprintf(tw, "Updates\t%s\n", updates)
		checked := p.RefreshedAt.Local().Format(time.RFC1123)
		if time.Since(*p.RefreshedAt) > staleLists {
			checked += " (old; refresh with sudo apt-get update)"
		}
		fmt.Fprintf(tw, "Lists from\t%s\n", checked)
	}
	auto := "on"
	if !st.Automatic {
		auto = "off (turn on with: sudo ki agent host auto-updates on)"
	}
	fmt.Fprintf(tw, "Automatic security updates\t%s\n", auto)
	if err := tw.Flush(); err != nil {
		return err
	}
	if p == nil || p.Total == 0 {
		return nil
	}

	fmt.Fprintln(w)
	tw = tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "PACKAGE\tINSTALLED\tAVAILABLE\tSECURITY")
	for _, it := range p.Items {
		sec := ""
		if it.Security {
			sec = "yes"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Name, it.Current, it.Candidate, sec)
	}
	if p.Truncated {
		fmt.Fprintf(tw, "... and %d more\n", p.Total-len(p.Items))
	}
	return tw.Flush()
}
