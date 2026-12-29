package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// ErrBlocked is Put's answer for a person an admin has blocked (Q46).
var ErrBlocked = errors.New("store: agent access blocked for this person")

// OfflineToken is a person's live row in person_offline_tokens: the offline
// token the broker mints agent tokens from, sealed by agenttoken.
type OfflineToken struct {
	Person      string
	Sealed      string // "v1." + base64, sealed by agenttoken
	Rev         string // new on every write
	Gen         string // new on collection only (Q47)
	CollectedAt time.Time
	UpdatedAt   time.Time
	// RefreshingUntil is the refresh lease (Q89); a time that has passed means no lease.
	RefreshingUntil time.Time
}

// OfflineRevocation is a token that a revoke, a block or a removal asked
// Keycloak to end, or that a mint rotated after such a revoke (Q103), and for
// which Keycloak has not yet given a final answer (Q87, Q95, Q96, Q102).
// Stored apart from the live token.
type OfflineRevocation struct {
	ID          string // its own key, new per row (Q108)
	Gen         string // the gen of the token row it came from; two rows can share one (Q103)
	Person      string
	Sealed      string    // the token row's sealed value, moved unchanged, or the rotated token sealed for the person (Q103)
	RequestedAt time.Time // when the revoke was asked for, or the rotated token was added
}

// OfflineTokens is person_offline_tokens, person_offline_revocations and
// person_agent_blocks: each person's sealed offline token, the tokens that
// wait for Keycloak to end them, and admins' blocks. Every write takes the
// person's write lock first (mutatePerson), so no two writes for one person
// interleave on either engine (Q100).
type OfflineTokens struct{ s *Store }

// OfflineTokens returns the offline token tables.
func (s *Store) OfflineTokens() *OfflineTokens { return &OfflineTokens{s} }

// Put stores the sealed token collected at sign-in with a new rev and a new
// gen, replacing the person's row. For a blocked person it writes no live
// row, adds sealed to person_offline_revocations with the new gen and a new
// id, commits, and answers that waiting row with ErrBlocked (Q109). Not
// audited.
func (o *OfflineTokens) Put(ctx context.Context, person, sealed string) (OfflineRevocation, error) {
	var refused OfflineRevocation
	err := o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.AgentBlocked(ctx, person)
		if err != nil {
			return effect{}, err
		}
		at := now()
		if n > 0 {
			refused = OfflineRevocation{ID: newID(), Gen: newID(), Person: person, Sealed: sealed, RequestedAt: dbtime.From(at).Time()}
			return effect{}, insertRevocation(ctx, q, refused)
		}
		return effect{}, q.UpsertOfflineToken(ctx, sqlcgen.UpsertOfflineTokenParams{
			Person: person, Sealed: sealed, Rev: newID(), Gen: newID(),
			CollectedAt: dbtime.From(at), UpdatedAt: dbtime.From(at),
		})
	})
	if err != nil {
		return OfflineRevocation{}, err
	}
	if refused.ID != "" {
		return refused, ErrBlocked
	}
	return OfflineRevocation{}, nil
}

// Get returns the person's live token; ErrNotFound when there is none.
func (o *OfflineTokens) Get(ctx context.Context, person string) (OfflineToken, error) {
	row, err := o.s.q.GetOfflineToken(ctx, person)
	if errors.Is(err, sql.ErrNoRows) {
		return OfflineToken{}, ErrNotFound
	}
	if err != nil {
		return OfflineToken{}, err
	}
	return offlineToken(row), nil
}

// Rotate replaces the sealed token where the row still has rev, with a new
// rev, the same gen and the lease cleared (Q89). Another rev is ErrConflict;
// no row, also after a revoke moved it (Q87, Q95), is ErrNotFound. Not
// audited.
func (o *OfflineTokens) Rotate(ctx context.Context, person, rev, sealed string) (string, error) {
	newRev := newID()
	err := o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.RotateOfflineToken(ctx, sqlcgen.RotateOfflineTokenParams{
			Sealed: sealed, Rev: newRev, UpdatedAt: dbtime.From(now()), Person: person, Rev_2: rev,
		})
		if err != nil || n > 0 {
			return effect{}, err
		}
		if _, err := q.GetOfflineToken(ctx, person); errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrNotFound
		} else if err != nil {
			return effect{}, err
		}
		return effect{}, ErrConflict
	})
	if err != nil {
		return "", err
	}
	return newRev, nil
}

// Delete deletes the person's live row and writes agent_access.revoke with
// it; false and no audit row when there was none. No production caller:
// Purge deletes by gen (DeleteGen), and a removal marks the token for
// revocation instead (Q96).
func (o *OfflineTokens) Delete(ctx context.Context, actor model.Actor, person string) (bool, error) {
	var gone bool
	err := o.s.mutatePerson(ctx, actor, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteOfflineToken(ctx, person)
		gone = n > 0
		return revokeEffect(person, gone), err
	})
	return gone, err
}

// DeleteRev deletes the person's live row where it still has rev. Not
// audited; the broker only, for a token Keycloak refused.
func (o *OfflineTokens) DeleteRev(ctx context.Context, person, rev string) (bool, error) {
	var gone bool
	err := o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteOfflineTokenRev(ctx, sqlcgen.DeleteOfflineTokenRevParams{Person: person, Rev: rev})
		gone = n > 0
		return effect{}, err
	})
	return gone, err
}

// DeleteGen deletes the person's live row where it still has gen, and writes
// agent_access.revoke with it; false and no audit row when a Put replaced
// the row or another caller deleted it. The janitor (Q75) and Purge (owner
// 2026-12-02).
func (o *OfflineTokens) DeleteGen(ctx context.Context, actor model.Actor, person, gen string) (bool, error) {
	var gone bool
	err := o.s.mutatePerson(ctx, actor, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteOfflineTokenGen(ctx, sqlcgen.DeleteOfflineTokenGenParams{Person: person, Gen: gen})
		gone = n > 0
		return revokeEffect(person, gone), err
	})
	return gone, err
}

// List returns every live row, for Purge. Waiting revocations are not live
// rows and are not in it.
func (o *OfflineTokens) List(ctx context.Context) ([]OfflineToken, error) {
	return offlineTokens(o.s.q.ListOfflineTokens(ctx))
}

// Expired returns the live rows whose token the provider last took before a
// time (updated_at: collected, or rotated since), for the janitor (Q75).
func (o *OfflineTokens) Expired(ctx context.Context, before time.Time) ([]OfflineToken, error) {
	return offlineTokens(o.s.q.ExpiredOfflineTokens(ctx, dbtime.From(before)))
}

// Block sets an admin's block on the person and, in the same transaction,
// moves their live row into person_offline_revocations with DELETE ...
// RETURNING: its gen and sealed value unchanged, a new id (Q87, Q101). It
// writes agent_access.revoke with the block whether or not a row was there
// (Q46). It answers the moved row and true, or false when there was none. A
// person already blocked keeps the first block's admin and time.
func (o *OfflineTokens) Block(ctx context.Context, actor model.Actor, person string) (OfflineRevocation, bool, error) {
	by, _ := ActorStrings(actor)
	var moved OfflineRevocation
	err := o.s.mutatePerson(ctx, actor, person, func(q *sqlcgen.Queries) (effect, error) {
		at := dbtime.From(now())
		if err := q.InsertAgentBlock(ctx, sqlcgen.InsertAgentBlockParams{Person: person, BlockedBy: by, BlockedAt: at}); err != nil {
			return effect{}, err
		}
		row, err := q.TakeOfflineToken(ctx, person)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return effect{}, err
		default:
			moved = OfflineRevocation{ID: newID(), Gen: row.Gen, Person: person, Sealed: row.Sealed, RequestedAt: at.Time()}
			if err := insertRevocation(ctx, q, moved); err != nil {
				return effect{}, err
			}
		}
		return revokeEffect(person, true), nil
	})
	if err != nil {
		return OfflineRevocation{}, false, err
	}
	return moved, moved.ID != "", nil
}

// MarkRevoking moves the person's live row into person_offline_revocations:
// it deletes the row with DELETE ... RETURNING and inserts exactly the row
// that gave back, its gen and sealed value unchanged, with a new id (Q101,
// Q108), and writes agent_access.revoke, all in one transaction under the
// person's write lock (Q94, Q100). It needs no key (Q96). ErrNotFound, with
// no audit row, when there is no live row.
func (o *OfflineTokens) MarkRevoking(ctx context.Context, actor model.Actor, person string) (OfflineRevocation, error) {
	var moved OfflineRevocation
	err := o.s.mutatePerson(ctx, actor, person, func(q *sqlcgen.Queries) (effect, error) {
		row, err := q.TakeOfflineToken(ctx, person)
		if errors.Is(err, sql.ErrNoRows) {
			return effect{}, ErrNotFound
		}
		if err != nil {
			return effect{}, err
		}
		moved = OfflineRevocation{ID: newID(), Gen: row.Gen, Person: person, Sealed: row.Sealed, RequestedAt: dbtime.From(now()).Time()}
		if err := insertRevocation(ctx, q, moved); err != nil {
			return effect{}, err
		}
		return revokeEffect(person, true), nil
	})
	if err != nil {
		return OfflineRevocation{}, err
	}
	return moved, nil
}

// AddRevoking adds a waiting row for a token a mint rotated after a revoke
// moved the person's row (Q103): sealed for the person, with the gen the
// mint read and a new id, beside any row with the same gen (Q108). Not
// audited.
func (o *OfflineTokens) AddRevoking(ctx context.Context, person, gen, sealed string) (OfflineRevocation, error) {
	added := OfflineRevocation{ID: newID(), Gen: gen, Person: person, Sealed: sealed}
	err := o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		added.RequestedAt = dbtime.From(now()).Time()
		return effect{}, insertRevocation(ctx, q, added)
	})
	if err != nil {
		return OfflineRevocation{}, err
	}
	return added, nil
}

// DeleteRevoking deletes the person's waiting row with that id, once
// Keycloak gave a final answer for it or its value does not open; false when
// there is none. person is for the write lock (Q100). Not audited: the
// revoke was audited when it was marked (Q94).
func (o *OfflineTokens) DeleteRevoking(ctx context.Context, person, id string) (bool, error) {
	var gone bool
	err := o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteOfflineRevocation(ctx, sqlcgen.DeleteOfflineRevocationParams{ID: id, Person: person})
		gone = n > 0
		return effect{}, err
	})
	return gone, err
}

// Revoking returns every waiting row, oldest request first, for the janitor
// and Purge (Q87, Q96). Live tokens are not in it.
func (o *OfflineTokens) Revoking(ctx context.Context) ([]OfflineRevocation, error) {
	rows, err := o.s.q.ListOfflineRevocations(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]OfflineRevocation, 0, len(rows))
	for _, r := range rows {
		out = append(out, OfflineRevocation{ID: r.ID, Gen: r.Gen, Person: r.Person, Sealed: r.Sealed, RequestedAt: r.RequestedAt.Time()})
	}
	return out, nil
}

// Lease takes the refresh lease (Q89): one conditional update, under the
// person's write lock, that sets refreshing_until to the database's now plus
// leaseFor where the row still has rev and its lease is before the
// database's now. The database reads now inside the update (Q105), so the
// caller passes only the length and replicas whose clocks differ judge a
// lease alike. It changes neither rev nor gen. False when another holds the
// lease, the row has another rev or there is no live row, also after a
// revoke moved it (Q95). Not audited.
//
// A by-hand statement, as lockPerson's is: the clock expression is the
// engine's own (nowMillisSQL), so sqlc cannot write it for both.
func (o *OfflineTokens) Lease(ctx context.Context, person, rev string, leaseFor time.Duration) (bool, error) {
	query := "UPDATE person_offline_tokens SET refreshing_until = " + o.s.nowMillisSQL + " + $1" +
		" WHERE person = $2 AND rev = $3 AND refreshing_until < " + o.s.nowMillisSQL
	var taken bool
	err := o.s.mutateFirst(ctx, model.Actor{}, func(tx *sql.Tx) error {
		if err := o.s.lockPerson(ctx, tx, person); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, query, leaseFor.Milliseconds(), person, rev)
		if err != nil {
			return fmt.Errorf("lease: %w", err)
		}
		n, err := res.RowsAffected()
		taken = n > 0
		return err
	}, func(*sqlcgen.Queries) (effect, error) { return effect{}, nil })
	return taken, err
}

// Release clears the refresh lease where the row still has rev, for a mint
// that did not rotate; it does nothing to a row with another rev or to no
// row (Q89). Not audited.
func (o *OfflineTokens) Release(ctx context.Context, person, rev string) error {
	return o.s.mutatePerson(ctx, model.Actor{}, person, func(q *sqlcgen.Queries) (effect, error) {
		return effect{}, q.ReleaseOfflineToken(ctx, sqlcgen.ReleaseOfflineTokenParams{Person: person, Rev: rev})
	})
}

// Unblock clears the person's block and writes agent_access.unblock when a
// block was there (Q59); false and no audit row when there was none.
func (o *OfflineTokens) Unblock(ctx context.Context, actor model.Actor, person string) (bool, error) {
	var gone bool
	err := o.s.mutatePerson(ctx, actor, person, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.DeleteAgentBlock(ctx, person)
		gone = n > 0
		if err != nil || !gone {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "agent_access.unblock", kind: "person", name: person}}, nil
	})
	return gone, err
}

// Blocked reports whether an admin has blocked the person.
func (o *OfflineTokens) Blocked(ctx context.Context, person string) (bool, error) {
	n, err := o.s.q.AgentBlocked(ctx, person)
	return n > 0, err
}

// revokeEffect is the agent_access.revoke audit row when a revoke happened.
func revokeEffect(person string, revoked bool) effect {
	if !revoked {
		return effect{}
	}
	return effect{audit: &auditRow{action: "agent_access.revoke", kind: "person", name: person}}
}

func insertRevocation(ctx context.Context, q *sqlcgen.Queries, r OfflineRevocation) error {
	return q.InsertOfflineRevocation(ctx, sqlcgen.InsertOfflineRevocationParams{
		ID: r.ID, Gen: r.Gen, Person: r.Person, Sealed: r.Sealed, RequestedAt: dbtime.From(r.RequestedAt),
	})
}

func offlineToken(r sqlcgen.PersonOfflineToken) OfflineToken {
	return OfflineToken{
		Person: r.Person, Sealed: r.Sealed, Rev: r.Rev, Gen: r.Gen,
		CollectedAt: r.CollectedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
		RefreshingUntil: time.UnixMilli(r.RefreshingUntil).UTC(),
	}
}

func offlineTokens(rows []sqlcgen.PersonOfflineToken, err error) ([]OfflineToken, error) {
	if err != nil {
		return nil, err
	}
	out := make([]OfflineToken, 0, len(rows))
	for _, r := range rows {
		out = append(out, offlineToken(r))
	}
	return out, nil
}
