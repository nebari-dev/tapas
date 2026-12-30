package store

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// OpenRunFor is how long a run may be open: longer than the work on a
// message with its restarts takes. One no gateway ended counts as private
// from then on.
const OpenRunFor = time.Hour

// since is what an ended run needs that was marked for something its app asked
// for later, in another chat: which is not said.
const since = "what you asked for in private since"

// OpenRunApp names an app as OpenRuns does, by its namespace and the name of
// its objects there (token.App).
func OpenRunApp(namespace, name string) string { return namespace + "/" + name }

// OpenRuns is the chat_open_runs table: the questions asked in a Slack
// channel that are answered there, until they take anything private.
type OpenRuns struct{ s *Store }

// OpenRuns returns the chat_open_runs table.
func (s *Store) OpenRuns() *OpenRuns { return &OpenRuns{s} }

// OpenRun is one of them.
type OpenRun struct {
	openedAt       time.Time
	private, ended bool
	// Needs is what it asked for first that is private.
	Needs string
}

// Open reports whether everyone may read what the run says, at now.
func (r OpenRun) Open(now time.Time) bool {
	return !r.private && !r.ended && now.Sub(r.openedAt) < OpenRunFor
}

// Private reports whether it asked for anything private.
func (r OpenRun) Private() bool { return r.private }

func marked(at time.Time) dbtime.NullTime {
	return dbtime.NullTime{Time: dbtime.From(at), Valid: true}
}

// Open records that conversation, of the chat app app, is answered in the
// open from now. One recorded before stays as it is, unless it ended and
// is not private.
func (x *OpenRuns) Open(ctx context.Context, conversation, app string, now time.Time) error {
	_, err := x.s.q.OpenChatRun(ctx, sqlcgen.OpenChatRunParams{Conversation: conversation, App: app, OpenedAt: dbtime.From(now)})
	return err
}

// Get is conversation's run; ErrNotFound when it has none.
func (x *OpenRuns) Get(ctx context.Context, conversation string) (OpenRun, error) {
	r, err := x.s.q.GetChatOpenRun(ctx, conversation)
	if errors.Is(err, sql.ErrNoRows) {
		return OpenRun{}, ErrNotFound
	}
	if err != nil {
		return OpenRun{}, err
	}
	return OpenRun{openedAt: r.OpenedAt.Time(), private: r.PrivateAt.Valid, ended: r.EndedAt.Valid, Needs: r.Needs}, nil
}

// Private marks every run of app that is not private so, ended ones too,
// because app asked for needs. It must have returned nil before app is given
// that.
func (x *OpenRuns) Private(ctx context.Context, app, needs string, now time.Time) error {
	_, err := x.s.q.MarkAppRunsPrivate(ctx, sqlcgen.MarkAppRunsPrivateParams{PrivateAt: marked(now), Needs: needs, Needs_2: since, App: app})
	return err
}

// PrivateRun marks conversation's run alone private.
func (x *OpenRuns) PrivateRun(ctx context.Context, conversation, needs string, now time.Time) error {
	_, err := x.s.q.MarkRunPrivate(ctx, sqlcgen.MarkRunPrivateParams{PrivateAt: marked(now), Needs: needs, Conversation: conversation})
	return err
}

// Any reports whether app has a run that is not private, which may be open
// again even when it ended, and whether one is answered in the open at now.
func (x *OpenRuns) Any(ctx context.Context, app string, now time.Time) (kept, live bool, err error) {
	n, err := x.s.q.CountAppOpenRuns(ctx, sqlcgen.CountAppOpenRunsParams{App: app, OpenedAt: dbtime.From(now.Add(-OpenRunFor))})
	return n.Kept > 0, n.Live > 0, err
}

// End records that conversation's question was answered.
func (x *OpenRuns) End(ctx context.Context, conversation string, now time.Time) error {
	_, err := x.s.q.EndChatOpenRun(ctx, sqlcgen.EndChatOpenRunParams{EndedAt: marked(now), Conversation: conversation})
	return err
}

// Moved records that conversation goes on in the thread of channel, in the
// person's direct messages.
func (x *OpenRuns) Moved(ctx context.Context, conversation, channel, thread string) error {
	_, err := x.s.q.MoveChatOpenRun(ctx, sqlcgen.MoveChatOpenRunParams{Channel: channel, Thread: thread, Conversation: conversation})
	return err
}

// At is the conversation that goes on in the thread of channel; "" for none.
func (x *OpenRuns) At(ctx context.Context, channel, thread string) (string, error) {
	c, err := x.s.q.ChatOpenRunAt(ctx, sqlcgen.ChatOpenRunAtParams{Channel: channel, Thread: thread})
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return c, err
}

// BridgeKey is what the gateway tells app's chat bridge it is the gateway
// by, the same on every replica: made when it is first asked for.
func (x *OpenRuns) BridgeKey(ctx context.Context, app string) (string, error) {
	got, err := x.s.q.ChatBridgeKey(ctx, app)
	if !errors.Is(err, sql.ErrNoRows) {
		return got, err
	}
	if _, err := x.s.q.AddChatBridgeKey(ctx, sqlcgen.AddChatBridgeKeyParams{App: app, BridgeKey: rand.Text()}); err != nil {
		return "", err
	}
	return x.s.q.ChatBridgeKey(ctx, app)
}
