package agenttoken

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/nebari-dev/javo/internal/ext/authprovider"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// People records what the provider says of a person; *store.People is one.
type People interface {
	BySubject(ctx context.Context, issuer, subject string) (model.Person, error)
	Reconfirm(ctx context.Context, name string, groups, providerRoles []string) error
	Revoked(ctx context.Context, name string) error
}

// ConfirmAll asks the provider about each person with a stored offline
// token, as the revalidation of a browser session does, so what acts for a
// person who never opens the browser (their API tokens, Slack) goes on while
// the provider vouches for them, with the groups they have now, and stops
// when it says they are gone. One person's failure is logged and leaves them
// as they are: the next run asks again, and MaxAge bounds it. A nil broker,
// no People or a provider that cannot confirm does nothing.
func (b *Broker) ConfirmAll(ctx context.Context) error {
	if b == nil || b.people == nil {
		return nil
	}
	c, ok := b.minter.(authprovider.OfflineConfirmer)
	if !ok {
		return nil
	}
	rows, err := b.rows.List(ctx)
	if err != nil {
		return fmt.Errorf("agenttoken: read the stored tokens: %w", err)
	}
	for _, r := range rows {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := b.confirm(ctx, c, r.Person); err != nil && !errors.Is(err, ErrSignInAgain) {
			slog.Warn("agent_token.not_confirmed", "person", r.Person, "err", err)
		}
	}
	return nil
}

// confirm is ConfirmAll for one person, under the lock and the refresh lease
// a mint takes, as the provider may rotate the token.
func (b *Broker) confirm(ctx context.Context, c authprovider.OfflineConfirmer, person string) error {
	defer b.locks.lock(person)()
	row, offline, err := b.read(ctx, person)
	if err != nil {
		return err
	}
	changed, leased, err := b.lease(ctx, row)
	if err != nil || changed {
		// Changed: a mint or a sign-in was first, and the next run asks.
		return err
	}
	cctx, cancel := context.WithDeadline(ctx, leased.Add(MintDeadline))
	claims, keep, cerr := c.ConfirmOffline(cctx, offline)
	cancel()
	wctx, wcancel := context.WithDeadline(context.WithoutCancel(ctx), leased.Add(b.leaseFor))
	defer wcancel()
	if keep == "" {
		if err := b.rows.Release(wctx, person, row.Rev); err != nil {
			return fmt.Errorf("agenttoken: release the refresh lease: %w", err)
		}
	} else {
		// Kept also when it is the same token: that dates it (Expired).
		sealed, err := b.vault.seal(person, keep)
		if err != nil {
			return err
		}
		if _, err := b.rotate(wctx, person, row.Rev, sealed); err != nil {
			if errors.Is(err, store.ErrNotFound) || errors.Is(err, store.ErrConflict) {
				return nil // revoked, or signed in again, while this ran
			}
			return fmt.Errorf("agenttoken: keep the rotated token: %w", err)
		}
	}
	switch {
	case errors.Is(cerr, authprovider.ErrRevoked), errors.Is(cerr, authprovider.ErrExpired):
		dropped, err := b.rows.DeleteRev(wctx, person, row.Rev)
		if err != nil {
			return fmt.Errorf("agenttoken: delete a refused token: %w", err)
		}
		b.cache.drop(person)
		if dropped && errors.Is(cerr, authprovider.ErrRevoked) {
			return b.people.Revoked(wctx, person)
		}
		return nil
	case cerr != nil:
		return cerr
	}
	who, err := b.people.BySubject(wctx, claims.Issuer, claims.Subject)
	if err != nil || who.Name != person {
		return errors.New("agenttoken: the stored token is another person's")
	}
	return b.people.Reconfirm(wctx, person, claims.Groups, claims.ProviderRoles)
}
