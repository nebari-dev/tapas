package usercmd

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/auth/local"
	"github.com/nebari-dev/javo/internal/auth/session"
	"github.com/nebari-dev/javo/internal/auth/token"
	"github.com/nebari-dev/javo/internal/cli/dbflag"
	"github.com/nebari-dev/javo/internal/cli/homeclaims"
	"github.com/nebari-dev/javo/internal/cli/wiring"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/naming"
	"github.com/nebari-dev/javo/internal/store"
)

// cliActor is who the audit log names for changes made by `javo user remove`.
var cliActor = model.Actor{System: model.SystemCLI}

func newUserRemoveCmd(newClaims homeclaims.Factory, openStore dbflag.Opener) *cobra.Command {
	var namespace string
	var deleteHome, deleteWork bool
	var cluster func() (executor string, onCluster bool, err error)
	cmd := &cobra.Command{
		Use:   "remove <identity name | username | email>",
		Short: "Remove a person (local account or single sign-on): end their sessions, revoke their API tokens and agent access, delete their secrets, connected accounts, permissions they gave apps and gap reports and forget their home",
		Long: "Finds the person by identity name (such as alice-1a2b3c4d), by local account name, or by the " +
			"username or email they sign in with (ignoring case). When more than one person matches, nothing is " +
			"removed and the command lists them; rerun with the identity name of the one to remove.\n\n" +
			"A local account is deleted, so it cannot sign in again. Someone who signs in through the identity " +
			"provider can sign in again, as the same person, until the provider stops them. Until they do, their last " +
			"sign-in counts as revoked: nothing acts for them and nothing is mailed to them.\n\n" +
			"While the person has apps or jobs nothing is removed, unless --delete-apps-and-jobs deletes them too.\n\n" +
			"Every workflow the person published is withdrawn from the shared workflows, with all its versions; " +
			"copies other people installed keep their files and keep running.\n\n" +
			"Every gap report the person sent is deleted, with what is attached to it; the issues filed on GitHub for them stay there, without their name.\n\n" +
			"The person's home folder is forgotten: it is no longer listed or backed up (its claims are labelled " +
			"javo.nebari.dev/forgotten=true so the controller does not find them again). Its files stay on " +
			"their claim, and the same person coming back gets them back (for a local account, `javo user add --reuse-person`), " +
			"unless --delete-home deletes them too. The same goes for the volumes of the Slack channels the person asked in, " +
			"but nobody gets those back: without --delete-home the command names their claims. " +
			"Neither removes the home's backups in the bucket: delete the repository homes/<namespace>/<identity name> " +
			"under the bucket's prefix to remove them.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			db, err := openStore(cmd.Context())
			if err != nil {
				return err
			}
			defer db.Close()
			r := remover{db: db, newClaims: newClaims, deleteWork: deleteWork, deleteHome: deleteHome}
			if executor, onCluster, err := cluster(); err != nil {
				return err
			} else if !onCluster {
				r.noCluster = executor
			}
			summary, err := r.remove(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), summary)
			return nil
		},
	}
	cluster = wiring.ClusterFlag(cmd.Flags())
	cmd.Flags().StringVar(&namespace, "namespace", "", "")
	_ = cmd.Flags().MarkDeprecated("namespace", "API tokens live in the database; the flag is ignored")
	cmd.Flags().BoolVar(&deleteWork, "delete-apps-and-jobs", false, "also delete the person's apps (with their previews) and jobs; without it the command refuses while they have any")
	cmd.Flags().BoolVar(&deleteHome, "delete-home", false, "also delete the files of the home folder and of their Slack channels (their claims); they cannot be brought back except from a backup")
	return cmd
}

// removal is the person a `javo user remove` argument names.
type removal struct {
	// name is the identity name: the owner of their sessions, tokens,
	// secrets, apps, jobs and home.
	name string
	// account is their local account's username; empty for single sign-on.
	account string
	// label describes them in messages.
	label string
	// issuer is the identity provider of someone who signs in through one.
	issuer string
}

type remover struct {
	db                     *store.Store
	newClaims              homeclaims.Factory
	deleteWork, deleteHome bool
	// noCluster is the executor's name where apps do not run on
	// Kubernetes: a home there is a Docker volume or a folder, not claims.
	// It is forgotten and never deleted.
	noCluster string
}

// find resolves who to one person. An identity name is unique and wins;
// otherwise a local account name, usernames and emails are gathered, and more
// than one person among them is refused.
func (r remover) find(ctx context.Context, who string) (removal, error) {
	people := r.db.People(store.IDRange{})
	if p, err := people.ByName(ctx, who); err == nil {
		return removalOf(p), nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return removal{}, err
	}
	found := map[string]removal{}
	if _, err := r.db.LocalAccounts().Get(ctx, who); err == nil {
		found[local.UserID(who)] = removal{name: local.UserID(who), account: who, label: who + " (local)"}
	} else if !errors.Is(err, store.ErrNotFound) {
		return removal{}, err
	}
	matches, err := people.ByLogin(ctx, who)
	if err != nil {
		return removal{}, err
	}
	for _, p := range matches {
		found[p.Name] = removalOf(p)
	}
	switch len(found) {
	case 0:
		return removal{}, fmt.Errorf("no person or local account matches %q (give an identity name, a local account name, or the username or email a person signs in with)", who)
	case 1:
		for _, m := range found {
			return m, nil
		}
	}
	lines := make([]string, 0, len(found))
	for _, m := range found {
		lines = append(lines, "  "+m.name+"  "+m.label)
	}
	sort.Strings(lines)
	return removal{}, fmt.Errorf("%q matches %d people, so nothing was removed; rerun with the identity name of the one to remove:\n%s",
		who, len(found), strings.Join(lines, "\n"))
}

func removalOf(p model.Person) removal {
	m := removal{name: p.Name, label: p.Label()}
	if p.Email != "" {
		m.label += " <" + p.Email + ">"
	}
	if p.Local() {
		m.account = p.Subjects[0].Subject
	} else if len(p.Subjects) > 0 {
		m.issuer = p.Subjects[0].Issuer
	}
	return m
}

// remove removes the person who names and returns what was done. A step that
// fails after the first change says so; rerunning finishes the rest.
func (r remover) remove(ctx context.Context, who string) (string, error) {
	if r.deleteHome && r.noCluster != "" {
		return "", fmt.Errorf("--delete-home is not available with executor %s: a home there is a Docker volume or a folder, which this command never removes; remove it yourself once the person is removed (nothing was removed)", r.noCluster)
	}
	m, err := r.find(ctx, who)
	if err != nil {
		return "", err
	}
	apps, jobs, err := r.work(ctx, m.name)
	if err != nil {
		return "", err
	}
	if !r.deleteWork && len(apps)+len(jobs) > 0 {
		return "", fmt.Errorf("%s %s still has %s; rerun with --delete-apps-and-jobs to delete them too (nothing was removed)",
			m.name, m.label, describeWork(apps, jobs))
	}
	failed := func(step string, err error) error {
		return fmt.Errorf("%s: %s failed, after earlier steps were done (rerun to finish): %w", m.name, step, err)
	}
	// The local account goes first, so no new session can start with it.
	if m.account != "" {
		users := &local.DBUsers{Accounts: r.db.LocalAccounts()}
		if err := users.Remove(ctx, m.account); err != nil && !errors.Is(err, local.ErrUserNotFound) {
			return "", failed("deleting the local account", err)
		}
	}
	if _, err := (&session.DBStore{Sessions: r.db.Sessions()}).DeleteFor(ctx, m.name); err != nil {
		return "", failed("ending their sessions", err)
	}
	if _, err := (&token.DBStore{Tokens: r.db.Tokens()}).DeleteFor(ctx, cliActor, m.name); err != nil {
		return "", failed("revoking their API tokens", err)
	}
	// Their last sign-in counts as revoked, so nothing acts for them or
	// tells them anything (mail) until they sign in again.
	if err := r.db.People(store.IDRange{}).Revoked(ctx, m.name); err != nil && !errors.Is(err, store.ErrNotFound) {
		return "", failed("forgetting their last sign-in", err)
	}
	// Marked, not deleted: the gateway's janitor (or Purge with agent
	// tokens off) ends it at Keycloak, which this process cannot reach
	// (Q96). Moving the sealed value needs no key. Waiting rows and a
	// block stay (Q60).
	agentRevoked := true
	if _, err := r.db.OfflineTokens().MarkRevoking(ctx, cliActor, m.name); errors.Is(err, store.ErrNotFound) {
		agentRevoked = false
	} else if err != nil {
		return "", failed("revoking their agent access", err)
	}
	// The controller removes each app's and job's objects, then its row.
	for _, a := range apps {
		if err := r.db.Apps().MarkDeleted(ctx, cliActor, a.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", failed("deleting app "+a.Name, err)
		}
	}
	for _, j := range jobs {
		if err := r.db.Jobs().MarkDeleted(ctx, cliActor, j.ID); err != nil && !errors.Is(err, store.ErrNotFound) {
			return "", failed("deleting job "+j.Name, err)
		}
	}
	if _, err := r.db.Secrets().DeleteFor(ctx, cliActor, m.name); err != nil {
		return "", failed("deleting their secrets", err)
	}
	// The CLI holds neither the gateway's sessions key nor its guarded
	// client, so the tokens are deleted without being revoked at the
	// vendor: Tapas can no longer use them, and they last at the vendor
	// until it expires or revokes them.
	if _, err := r.db.ConnectorConnections().DeleteForSubject(ctx, cliActor, m.name); err != nil {
		return "", failed("deleting their connected accounts", err)
	}
	// What they let apps call as them: the same person coming back is asked
	// again.
	if _, err := r.db.AppCallConsents().DeleteFor(ctx, cliActor, m.name); err != nil {
		return "", failed("deleting the permissions they gave apps", err)
	}
	// Withdrawn from the catalogue, each audited; copies other people
	// installed keep their files and keep running.
	withdrawn, err := r.db.Workflows().WithdrawFor(ctx, cliActor, m.name)
	if err != nil {
		return "", failed("withdrawing their published workflows", err)
	}
	// Deleted, not kept anonymous: what a report holds (their words, and
	// later their screenshots and chats) is the person's own. The issue it
	// became on GitHub stays, without their name.
	gaps, err := r.db.GapReports().DeleteFor(ctx, cliActor, m.name)
	if err != nil {
		return "", failed("deleting their gap reports", err)
	}
	if err := r.db.AgentSettings().Delete(ctx, m.name); err != nil {
		return "", failed("deleting their agent model setting", err)
	}
	if err := r.db.PersonModels().Delete(ctx, m.name); err != nil {
		return "", failed("deleting their model list", err)
	}
	homes, err := r.db.Homes().ListByOwner(ctx, m.name)
	if err != nil {
		return "", failed("reading their home", err)
	}
	channels, err := r.channels(ctx, m.name)
	if err != nil {
		return "", failed("reading where they were answered in Slack channels", err)
	}
	// The claims are found by their owner, a channel's with the home's, and
	// also where the person has no home.
	for _, c := range channels {
		homes = append(homes, c.Home())
	}
	if r.noCluster != "" {
		// No claims to mark: the volume or folder stays as it is, and the
		// same person coming back finds it by its name.
	} else if r.deleteHome && len(homes) > 0 {
		if err := r.claims(func(c homeclaims.Claims) error { return c.Delete(ctx, homes) }); err != nil {
			return "", failed("deleting their home's files (rerun with --delete-home)", err)
		}
	} else if len(homes) > 0 {
		// Marked before the rows go, so the controller's volume finder never
		// sees the claims without a row and without the mark.
		if err := r.claims(func(c homeclaims.Claims) error { return c.Forget(ctx, homes) }); err != nil {
			return "", failed("marking their home's claims forgotten", err)
		}
	}
	if _, err := r.db.Homes().DeleteFor(ctx, cliActor, m.name); err != nil {
		return "", failed("forgetting their home", err)
	}
	if err := r.db.Channels().DeleteFor(ctx, m.name); err != nil {
		return "", failed("forgetting where they were answered in Slack channels", err)
	}

	if err := r.db.SlackFiles().DeleteFor(ctx, m.name); err != nil {
		return "", failed("forgetting the files they sent in Slack", err)
	}

	done := []string{"signed out", "API tokens revoked"}
	if agentRevoked {
		done = append(done, "agent access revoked")
	}
	done = append(done, "secrets deleted", "connected accounts deleted", "permissions they gave apps deleted")
	switch withdrawn {
	case 0:
	case 1:
		done = append(done, "1 published workflow withdrawn")
	default:
		done = append(done, fmt.Sprintf("%d published workflows withdrawn", withdrawn))
	}
	switch gaps {
	case 0:
	case 1:
		done = append(done, "1 gap report deleted")
	default:
		done = append(done, fmt.Sprintf("%d gap reports deleted", gaps))
	}
	if m.account != "" {
		done = append([]string{"local account deleted"}, done...)
	}
	if len(apps)+len(jobs) > 0 {
		done = append(done, describeWork(apps, jobs)+" deleted")
	}
	if r.deleteHome {
		done = append(done, "home and its files deleted")
	} else {
		done = append(done, "home forgotten (its files are kept)")
	}
	var kept []string
	for _, c := range channels {
		if r.deleteHome || r.noCluster != "" {
			break
		}
		kept = append(kept, c.Namespace+"/"+naming.ChannelClaimName(c.ID), c.Namespace+"/"+naming.ChannelPrivateClaimName(c.ID))
	}
	out := fmt.Sprintf("removed %s %s: %s", m.name, m.label, strings.Join(done, ", "))
	if len(kept) > 0 {
		out += "\nthe volumes of their Slack channels, with what was said there, are kept (--delete-home would have deleted them); delete these claims (persistentvolumeclaim) when nobody needs them, some may not exist: " + strings.Join(kept, ", ")
	}
	if m.issuer != "" {
		out += fmt.Sprintf("\nthey sign in through %s and can sign in again until it stops them", m.issuer)
	}
	return out, nil
}

// channels are those the person was answered in.
func (r remover) channels(ctx context.Context, owner string) ([]model.Channel, error) {
	all, err := r.db.Channels().List(ctx)
	return slices.DeleteFunc(all, func(c model.Channel) bool { return c.Owner != owner }), err
}

// work returns the person's live apps (previews included) and jobs.
func (r remover) work(ctx context.Context, owner string) ([]model.App, []model.Job, error) {
	apps, err := r.db.Apps().List(ctx, owner, true)
	if err != nil {
		return nil, nil, err
	}
	jobs, err := r.db.Jobs().List(ctx, owner)
	if err != nil {
		return nil, nil, err
	}
	return apps, jobs, nil
}

func describeWork(apps []model.App, jobs []model.Job) string {
	var names []string
	for _, a := range apps {
		names = append(names, "app "+a.Name)
	}
	for _, j := range jobs {
		names = append(names, "job "+j.Name)
	}
	return strings.Join(names, ", ")
}

// claims does do to the homes' claims of the cluster.
func (r *remover) claims(do func(homeclaims.Claims) error) error {
	c, err := homeclaims.Open(r.newClaims)
	if err != nil {
		return err
	}
	return do(c)
}
