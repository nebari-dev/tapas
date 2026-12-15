package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// Talk is a conversation between two people: Starter, who started it, and
// Invitee, whom they invited. Both are people's names.
type Talk struct {
	ID        string
	Topic     string
	Starter   string
	Invitee   string
	CreatedAt time.Time
	// UpdatedAt is the time of the last message, or CreatedAt.
	UpdatedAt time.Time
	// Steps is the last proposal of next steps; StepsRev counts proposals
	// from 1 (0: none yet). StarterAccepted and InviteeAccepted are the
	// proposal each person accepted. AgreedAt is set once both accepted
	// the same one; the talk then takes no more messages or proposals.
	Steps                            []TalkStep
	StepsRev                         int64
	StarterAccepted, InviteeAccepted int64
	AgreedAt                         time.Time
}

// TalkStep is one next step: what to do, the person who owns it (a name)
// and by when (YYYY-MM-DD).
type TalkStep struct {
	What  string `json:"what"`
	Owner string `json:"owner"`
	Due   string `json:"due"`
}

// ErrTalkAgreed is a write to a talk whose next steps both people
// accepted.
var ErrTalkAgreed = errors.New("store: the talk is agreed")

// TalkMessage is one message of a talk; Seq counts from 1. Author is the
// person's name, or "" for the facilitator's reply.
type TalkMessage struct {
	Seq       int64
	Author    string
	Text      string
	CreatedAt time.Time
}

// Talks is the talks and talk_messages tables. Every method takes the
// person asking and answers ErrNotFound unless they are the talk's starter
// or invitee: there is no way to read or write a talk as anyone else.
// Writes are not audited: an audit row would tell admins who talks with
// whom.
type Talks struct{ s *Store }

// Talks returns the talks tables.
func (s *Store) Talks() *Talks { return &Talks{s} }

// Start stores a new talk with a new id and returns it. UpdatedAt is
// CreatedAt.
func (t *Talks) Start(ctx context.Context, talk Talk) (Talk, error) {
	talk.ID = newID()
	talk.UpdatedAt = talk.CreatedAt
	err := t.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.InsertTalk(ctx, sqlcgen.InsertTalkParams{
			ID: talk.ID, Topic: talk.Topic, Starter: talk.Starter, Invitee: talk.Invitee,
			CreatedAt: dbtime.From(talk.CreatedAt), UpdatedAt: dbtime.From(talk.CreatedAt),
		})
	})
	if err != nil {
		return Talk{}, err
	}
	return talk, nil
}

// Get returns the talk id as person sees it.
func (t *Talks) Get(ctx context.Context, id, person string) (Talk, error) {
	r, err := t.s.q.GetTalk(ctx, sqlcgen.GetTalkParams{ID: id, Person: person})
	if errors.Is(err, sql.ErrNoRows) {
		return Talk{}, ErrNotFound
	}
	if err != nil {
		return Talk{}, err
	}
	return talkOf(r)
}

// List returns the talks person started or was invited to, the one with
// the latest message first.
func (t *Talks) List(ctx context.Context, person string) ([]Talk, error) {
	rows, err := t.s.q.ListTalks(ctx, person)
	if err != nil {
		return nil, err
	}
	out := make([]Talk, len(rows))
	for i, r := range rows {
		if out[i], err = talkOf(r); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Post adds person's message to the talk and returns it.
func (t *Talks) Post(ctx context.Context, id, person, text string, at time.Time) (TalkMessage, error) {
	return t.add(ctx, id, person, person, text, at)
}

// Reply adds the facilitator's reply (no author) to the talk, for person,
// who must be one of its two people, and returns it.
func (t *Talks) Reply(ctx context.Context, id, person, text string, at time.Time) (TalkMessage, error) {
	return t.add(ctx, id, person, "", text, at)
}

// add adds a message by author to the talk as person sees it.
func (t *Talks) add(ctx context.Context, id, person, author, text string, at time.Time) (TalkMessage, error) {
	m := TalkMessage{Author: author, Text: text, CreatedAt: at}
	err := t.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.TouchTalk(ctx, sqlcgen.TouchTalkParams{UpdatedAt: dbtime.From(at), ID: id, Person: person})
		if err != nil {
			return err
		}
		if n == 0 {
			return t.whyNot(ctx, q, id, person)
		}
		if m.Seq, err = q.NextTalkSeq(ctx, id); err != nil {
			return err
		}
		return q.InsertTalkMessage(ctx, sqlcgen.InsertTalkMessageParams{
			TalkID: id, Seq: m.Seq, Author: author, Body: text, CreatedAt: dbtime.From(at),
		})
	})
	if err != nil {
		return TalkMessage{}, err
	}
	return m, nil
}

// Messages returns the talk's messages in order.
func (t *Talks) Messages(ctx context.Context, id, person string) ([]TalkMessage, error) {
	if _, err := t.Get(ctx, id, person); err != nil {
		return nil, err
	}
	rows, err := t.s.q.ListTalkMessages(ctx, sqlcgen.ListTalkMessagesParams{TalkID: id, Person: person})
	if err != nil {
		return nil, err
	}
	out := make([]TalkMessage, len(rows))
	for i, r := range rows {
		out[i] = TalkMessage{Seq: r.Seq, Author: r.Author, Text: r.Body, CreatedAt: r.CreatedAt.Time()}
	}
	return out, nil
}

// Propose replaces the talk's proposed next steps, for person, and returns
// the new proposal's rev.
func (t *Talks) Propose(ctx context.Context, id, person string, steps []TalkStep) (int64, error) {
	raw, err := json.Marshal(steps)
	if err != nil {
		return 0, fmt.Errorf("encoding the steps: %w", err)
	}
	var rev int64
	err = t.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.ProposeTalkSteps(ctx, sqlcgen.ProposeTalkStepsParams{Steps: string(raw), ID: id, Person: person})
		if err != nil {
			return err
		}
		if n == 0 {
			return t.whyNot(ctx, q, id, person)
		}
		r, err := q.GetTalk(ctx, sqlcgen.GetTalkParams{ID: id, Person: person})
		rev = r.StepsRev
		return err
	})
	return rev, err
}

// Accept records that person accepts proposal rev and, when the other
// person accepted it too, agrees the talk at at. ErrConflict: rev is not
// the talk's newest proposal.
func (t *Talks) Accept(ctx context.Context, id, person string, rev int64, at time.Time) (Talk, error) {
	var out Talk
	err := t.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		r, err := q.GetTalk(ctx, sqlcgen.GetTalkParams{ID: id, Person: person})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		n, err := q.AcceptTalkSteps(ctx, sqlcgen.AcceptTalkStepsParams{Person: person, ID: id, Rev: rev})
		if err != nil {
			return err
		}
		if n == 0 {
			if r.AgreedAt.Valid {
				return ErrTalkAgreed
			}
			return ErrConflict
		}
		if err := q.AgreeTalk(ctx, sqlcgen.AgreeTalkParams{AgreedAt: dbtime.NullTime{Time: dbtime.From(at), Valid: true}, ID: id}); err != nil {
			return err
		}
		if r, err = q.GetTalk(ctx, sqlcgen.GetTalkParams{ID: id, Person: person}); err != nil {
			return err
		}
		out, err = talkOf(r)
		return err
	})
	return out, err
}

// whyNot is the error of a write to talk id that changed no row: the talk
// is agreed, or not one person may see.
func (t *Talks) whyNot(ctx context.Context, q *sqlcgen.Queries, id, person string) error {
	r, err := q.GetTalk(ctx, sqlcgen.GetTalkParams{ID: id, Person: person})
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case r.AgreedAt.Valid:
		return ErrTalkAgreed
	}
	return ErrNotFound
}

func talkOf(r sqlcgen.Talk) (Talk, error) {
	out := Talk{ID: r.ID, Topic: r.Topic, Starter: r.Starter, Invitee: r.Invitee,
		CreatedAt: r.CreatedAt.Time(), UpdatedAt: r.UpdatedAt.Time(),
		StepsRev: r.StepsRev, StarterAccepted: r.StarterAccepted, InviteeAccepted: r.InviteeAccepted}
	if r.AgreedAt.Valid {
		out.AgreedAt = r.AgreedAt.Time.Time()
	}
	if err := json.Unmarshal([]byte(r.Steps), &out.Steps); err != nil {
		return Talk{}, fmt.Errorf("decoding the steps of talk %s: %w", r.ID, err)
	}
	return out, nil
}
