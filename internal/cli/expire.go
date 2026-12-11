package cli

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Enforc3rr/agentctl/internal/app"
)

// maxBindingLife is the longest a time-boxed binding may last.
const maxBindingLife = 90 * 24 * time.Hour

// parseDuration reads a Go duration and also accepts a leading day count:
// "4h", "2d", "1d12h".
func parseDuration(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	var days time.Duration
	if i := strings.Index(s, "d"); i > 0 {
		n, err := strconv.Atoi(s[:i])
		if err != nil || n < 0 {
			return 0, fmt.Errorf("invalid duration %q (examples: 4h, 30m, 2d)", s)
		}
		days = time.Duration(n) * 24 * time.Hour
		if s = s[i+1:]; s == "" {
			return days, nil
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("invalid duration %q (examples: 4h, 30m, 2d)", s)
	}
	return days + d, nil
}

// parseExpiry turns --for / --until into an expiry time. Both empty means no
// expiry (nil).
func parseExpiry(forStr, until string, now time.Time) (*time.Time, error) {
	if forStr != "" && until != "" {
		return nil, errors.New("use either --for or --until, not both")
	}
	var at time.Time
	switch {
	case forStr != "":
		d, err := parseDuration(forStr)
		if err != nil {
			return nil, err
		}
		at = now.Add(d)
	case until != "":
		t, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return nil, fmt.Errorf("invalid --until %q: use RFC3339, e.g. 2026-12-31T18:00:00Z", until)
		}
		at = t
	default:
		return nil, nil
	}
	if !at.After(now) {
		return nil, errors.New("the expiry must be in the future")
	}
	if at.Sub(now) > maxBindingLife {
		return nil, errors.New("the expiry is more than 90 days away: bindings can be time-boxed for at most 90 days")
	}
	at = at.UTC().Truncate(time.Second)
	return &at, nil
}

// expirySuffix formats an expiry text for appending to a role line.
func expirySuffix(text string) string {
	if text == "" {
		return ""
	}
	return "  (" + text + ")"
}

func expireCmd() *cobra.Command {
	var dry bool
	c := &cobra.Command{
		Use:   "expire",
		Short: "Remove bindings whose time is up and delete their cloud resources",
		Long: `Finds every binding made with --for or --until whose expiry has passed, asks
for confirmation, and unbinds each one, deleting the cloud resources made for it.
Credentials stop being issued at expiry, but the cloud resources stay until
this command runs: run it from cron or CI (agentctl expire -y).`,
		Example: `  agentctl expire --dry-run
  agentctl expire -y`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			a, err := openApp(cmd)
			if err != nil {
				return err
			}
			items, err := a.ListExpired()
			if err != nil {
				return err
			}
			w := cmd.OutOrStdout()
			if len(items) == 0 {
				if g.json {
					return printJSON(w, []app.ExpiredBinding{})
				}
				fmt.Fprintln(w, "No expired bindings.")
				return nil
			}
			if dry {
				if g.json {
					return printJSON(w, items)
				}
				printExpired(w, "Expired bindings (dry run, nothing removed)", items)
				return nil
			}
			if !g.json {
				printExpired(cmd.ErrOrStderr(), "Expired bindings", items)
			}
			ok, err := confirm(cmd, fmt.Sprintf("Unbind %d expired binding(s) and delete their cloud resources?", len(items)))
			if err != nil || !ok {
				return orAbort(err)
			}
			items = a.Expire(items)
			failed := 0
			for _, it := range items {
				if it.Error != "" {
					failed++
				}
			}
			if g.json {
				if err := printJSON(w, items); err != nil {
					return err
				}
			} else {
				for _, it := range items {
					if it.Error != "" {
						fmt.Fprintf(w, "FAILED   %s / %s: %s\n", it.Agent, it.Role, it.Error)
					} else {
						fmt.Fprintf(w, "Removed  %s / %s\n", it.Agent, it.Role)
					}
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d expired binding(s) could not be removed", failed, len(items))
			}
			return nil
		},
	}
	c.Flags().BoolVar(&dry, "dry-run", false, "only list the expired bindings")
	return c
}

func printExpired(w io.Writer, title string, items []app.ExpiredBinding) {
	fmt.Fprintln(w, title+":")
	for _, it := range items {
		fmt.Fprintf(w, "  %s / %s (%s), expired %s\n", it.Agent, it.Role, it.Module, it.ExpiresAt.Format(time.RFC3339))
	}
}
