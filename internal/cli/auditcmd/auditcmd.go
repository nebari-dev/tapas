// Package auditcmd is `javo audit`: what an operator does with audit events
// that export set aside, or left waiting.
package auditcmd

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/cli/dbflag"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// cliActor is who the audit log names for what these commands change, as
// for `javo user remove`.
var cliActor = model.Actor{System: model.SystemCLI}

// New is `javo audit set-aside list | retry | discard`. The commands only
// change the export state of rows, so they need no running gateway and work
// with export off. openStore nil means open the database the flags name.
func New(openStore dbflag.Opener) *cobra.Command {
	audit := &cobra.Command{Use: "audit", Short: "Work with audit events that export did not send"}
	openStore = dbflag.OrRegister(openStore, audit.PersistentFlags())
	setAside := &cobra.Command{Use: "set-aside", Short: "List, retry or discard the audit events export set aside"}
	setAside.AddCommand(newListCmd(openStore), newRetryCmd(openStore), newDiscardCmd(openStore))
	audit.AddCommand(setAside)
	return audit
}

// listLimit is the most events `list` shows.
const listLimit = 1000

const (
	outputTable = "table"
	outputJSON  = "json"
)

// setAsideJSON is one event in `list --output json`. It holds what the
// table does, and no event value.
type setAsideJSON struct {
	ID       string    `json:"id"`
	At       time.Time `json:"at"`
	Action   string    `json:"action"`
	FailedAt time.Time `json:"set_aside_at"`
	Failure  string    `json:"failure"`
}

func newListCmd(openStore dbflag.Opener) *cobra.Command {
	var output string
	cmd := &cobra.Command{
		Use:   "list [--output table|json]",
		Short: "List the audit events export set aside, the first set aside first",
		Long: "Lists the events export set aside: the audit log refused them for good, or they broke a rule of the " +
			"audit event format. Each shows its ID, its own time (EVENT TIME), its action, when it was set aside " +
			"and why (the status or the rule's name). They are shown in the order they were set aside, the first " +
			fmt.Sprintf("set aside first, not by event time; at most %d are shown. ", listLimit) +
			"--output json prints them as a JSON list for scripts. It shows nothing when export is off and nothing was set aside.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if output != outputTable && output != outputJSON {
				return fmt.Errorf("--output must be %s or %s, not %q", outputTable, outputJSON, output)
			}
			return dbflag.With(cmd.Context(), openStore, func(db *store.Store) error {
				rows, err := db.AuditExport().SetAsideList(cmd.Context(), listLimit)
				if err != nil {
					return err
				}
				out := cmd.OutOrStdout()
				if output == outputJSON {
					list := make([]setAsideJSON, len(rows))
					for i, r := range rows {
						list[i] = setAsideJSON{ID: r.ID, At: r.At.UTC(), Action: r.Action, FailedAt: r.FailedAt.UTC(), Failure: r.Failure}
					}
					enc := json.NewEncoder(out)
					enc.SetIndent("", "  ")
					if err := enc.Encode(list); err != nil {
						return err
					}
					if len(rows) == listLimit {
						fmt.Fprintf(cmd.ErrOrStderr(), "Showing the first %d set aside; more may be set aside.\n", listLimit)
					}
					return nil
				}
				if len(rows) == 0 {
					fmt.Fprintln(out, "No set-aside events.")
					return nil
				}
				w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				fmt.Fprintln(w, "ID\tEVENT TIME\tACTION\tSET ASIDE AT\tFAILURE")
				for _, r := range rows {
					fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", r.ID, r.At.UTC().Format(time.RFC3339), r.Action, r.FailedAt.UTC().Format(time.RFC3339), r.Failure)
				}
				if err := w.Flush(); err != nil {
					return err
				}
				if len(rows) == listLimit {
					fmt.Fprintf(out, "Showing the first %d set aside; more may be set aside.\n", listLimit)
				}
				return nil
			})
		},
	}
	cmd.Flags().StringVarP(&output, "output", "o", outputTable, "table or json")
	return cmd
}

func newRetryCmd(openStore dbflag.Opener) *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "retry <id>... | --all",
		Short: "Make set-aside events wait again, so export sends them",
		Long: "Makes each named set-aside event (or all of them with --all) wait again. Export sends it at its next " +
			"tick, in the order of the event's own time, and sets it aside again if the audit log refuses it again. " +
			"The audit log refuses an event that is behind its newest event from Tapas by more than its out-of-order window, " +
			"so retrying an event older than that fails again; discard it instead. " +
			"An ID that is not set aside is reported and the exit code is non-zero; the others are still done. " +
			"Each retry is itself audited.",
		Args: func(cmd *cobra.Command, args []string) error { return needIDs(args, all) },
		RunE: func(cmd *cobra.Command, args []string) error {
			return dbflag.With(cmd.Context(), openStore, func(db *store.Store) error {
				return answer(cmd, db, args, all, "retried", db.AuditExport().Retry)
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "retry every set-aside event")
	return cmd
}

func newDiscardCmd(openStore dbflag.Opener) *cobra.Command {
	var all, yes bool
	var waitingBefore string
	cmd := &cobra.Command{
		Use:   "discard <id>... | --all | --waiting-before <RFC 3339 time>",
		Short: "Mark set-aside events, or old waiting events, not for export",
		Long: "Marks each named set-aside event (or all of them with --all) not for export, which clears the alert. " +
			"The events stay in Tapas's database and on the Audit page; they are never sent. " +
			"An ID that is not set aside is reported and the exit code is non-zero; the others are still done.\n\n" +
			"--waiting-before takes no ID: it says how many waiting events are older than the time (RFC 3339, with a zone, " +
			"such as 2026-01-01T00:00:00Z, and not in the future), asks to confirm, and marks them not for export. " +
			"Use it for a backlog the audit log will no longer take, such as before turning export on after a long time.\n\n" +
			"Without --yes it asks to confirm. Each discard is itself audited.",
		Args: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("waiting-before") {
				if all || len(args) > 0 {
					return errors.New("--waiting-before takes no ID and cannot be used with --all")
				}
				return nil
			}
			return needIDs(args, all)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			var before time.Time
			if cmd.Flags().Changed("waiting-before") {
				var err error
				if before, err = parseBefore(waitingBefore, time.Now()); err != nil {
					return err
				}
			}
			return dbflag.With(cmd.Context(), openStore, func(db *store.Store) error {
				if cmd.Flags().Changed("waiting-before") {
					return discardWaiting(cmd, db, before, yes)
				}
				return discard(cmd, db, args, all, yes)
			})
		},
	}
	cmd.Flags().BoolVar(&all, "all", false, "discard every set-aside event")
	cmd.Flags().BoolVar(&yes, "yes", false, "do not ask to confirm")
	cmd.Flags().StringVar(&waitingBefore, "waiting-before", "", "discard the waiting events older than this RFC 3339 time (with a zone, not in the future) instead of set-aside ones")
	return cmd
}

// needIDs refuses neither IDs nor --all, and both.
func needIDs(args []string, all bool) error {
	switch {
	case all && len(args) > 0:
		return errors.New("give event IDs or --all, not both")
	case !all && len(args) == 0:
		return errors.New("give the IDs of set-aside events (see `javo audit set-aside list`) or --all")
	}
	return nil
}

// parseBefore reads an RFC 3339 time that names its zone and is not after
// now: a later time would take the events written meanwhile.
func parseBefore(s string, now time.Time) (time.Time, error) {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		return time.Time{}, fmt.Errorf("--waiting-before %q is not an RFC 3339 time with a zone, such as 2026-01-01T00:00:00Z", s)
	}
	if t.After(now) {
		return time.Time{}, fmt.Errorf("--waiting-before %s is in the future: it would discard events that are not old (nothing was changed)", s)
	}
	return t, nil
}

// ids answers the events to act on: the arguments without repeats, or every
// set-aside event with --all.
func ids(ctx context.Context, db *store.Store, args []string, all bool) ([]string, error) {
	if !all {
		seen := map[string]bool{}
		var out []string
		for _, a := range args {
			if !seen[a] {
				seen[a] = true
				out = append(out, a)
			}
		}
		return out, nil
	}
	rows, err := db.AuditExport().SetAsideList(ctx, math.MaxInt32)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = r.ID
	}
	return out, nil
}

// answer applies do to each event, reports the ones that are not set aside
// or that failed, finishes the rest, and fails when any did.
func answer(cmd *cobra.Command, db *store.Store, args []string, all bool, verb string, do func(context.Context, model.Actor, string) error) error {
	list, err := ids(cmd.Context(), db, args, all)
	if err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	if len(list) == 0 {
		fmt.Fprintln(out, "No set-aside events.")
		return nil
	}
	var done, failed int
	for _, id := range list {
		switch err := do(cmd.Context(), cliActor, id); {
		case err == nil:
			done++
		case errors.Is(err, store.ErrNotFound):
			failed++
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: not set aside (it may be waiting, sent, discarded or unknown); left as it is\n", id)
		default:
			failed++
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: failed: %v\n", id, err)
		}
	}
	fmt.Fprintf(out, "%d %s.\n", done, verb)
	if failed > 0 {
		return fmt.Errorf("%d of %d events were not %s", failed, len(list), verb)
	}
	return nil
}

func discard(cmd *cobra.Command, db *store.Store, args []string, all, yes bool) error {
	list, err := ids(cmd.Context(), db, args, all)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		fmt.Fprintln(cmd.OutOrStdout(), "No set-aside events.")
		return nil
	}
	if !yes {
		ok, err := confirm(cmd, fmt.Sprintf("Mark %d set-aside events not for export? They stay in the database and are never sent.", len(list)))
		if err != nil || !ok {
			return err
		}
	}
	return answer(cmd, db, list, false, "discarded", db.AuditExport().Discard)
}

func discardWaiting(cmd *cobra.Command, db *store.Store, before time.Time, yes bool) error {
	out := cmd.OutOrStdout()
	n, err := db.AuditExport().WaitingBefore(cmd.Context(), before)
	if err != nil {
		return err
	}
	when := before.UTC().Format(time.RFC3339)
	fmt.Fprintf(out, "%d waiting events are older than %s.\n", n, when)
	if n == 0 {
		fmt.Fprintln(out, "Nothing was changed.")
		return nil
	}
	if !yes {
		ok, err := confirm(cmd, "Mark them not for export? They stay in the database and are never sent.")
		if err != nil || !ok {
			return err
		}
	}
	got, err := db.AuditExport().DiscardWaitingBefore(cmd.Context(), cliActor, before)
	if err != nil {
		return err
	}
	fmt.Fprintf(out, "%d waiting events discarded.\n", got)
	return nil
}

// confirm asks question and reads one line from standard input; anything but
// y or yes, and no input at all, is a no. A no says nothing was changed and
// is not an error.
func confirm(cmd *cobra.Command, question string) (bool, error) {
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "%s [y/N] ", question)
	line, err := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	fmt.Fprintln(out, "\nNothing was changed (use --yes to skip this question).")
	return false, nil
}
