package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// TableChannels is the channels table in the change feed.
const TableChannels = "channels"

// Channels is the channels table.
type Channels struct{ s *Store }

// Channels returns the channels table.
func (s *Store) Channels() *Channels { return &Channels{s} }

// Ensure returns owner's open channel for place, made in namespace when
// there is none.
func (c *Channels) Ensure(ctx context.Context, namespace, owner, place string, at time.Time) (model.Channel, error) {
	var out model.Channel
	err := c.s.inTxAnnounce(ctx, func(q *sqlcgen.Queries) ([]Change, error) {
		n, err := q.InsertChannel(ctx, sqlcgen.InsertChannelParams{
			ID: newID(), Namespace: namespace, Owner: owner, Place: place, CreatedAt: dbtime.From(at), UsedAt: dbtime.From(at),
		})
		if err != nil {
			return nil, err
		}
		row, err := q.GetOpenChannel(ctx, sqlcgen.GetOpenChannelParams{Owner: owner, Place: place})
		if err != nil {
			return nil, err
		}
		if out, err = channelOf(row); err != nil || n == 0 {
			return nil, err
		}
		return []Change{{TableChannels, out.ID}}, nil
	})
	return out, err
}

// Get returns the channel with id, also a closed one, or ErrNotFound.
func (c *Channels) Get(ctx context.Context, id string) (model.Channel, error) {
	row, err := c.s.q.GetChannel(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return model.Channel{}, ErrNotFound
	} else if err != nil {
		return model.Channel{}, err
	}
	return channelOf(row)
}

// List returns every channel, closed ones included, oldest first.
func (c *Channels) List(ctx context.Context) ([]model.Channel, error) {
	rows, err := c.s.q.ListChannels(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]model.Channel, len(rows))
	for i, row := range rows {
		if out[i], err = channelOf(row); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Use records that the channel was asked something at at.
func (c *Channels) Use(ctx context.Context, id string, at time.Time) error {
	return c.change(ctx, id, func(q *sqlcgen.Queries) (int64, error) {
		return q.UseChannel(ctx, sqlcgen.UseChannelParams{UsedAt: dbtime.From(at), ID: id})
	})
}

// SetStatus records the state of the channel's volume.
func (c *Channels) SetStatus(ctx context.Context, id string, st model.HomeStatus) error {
	text, err := marshal(st, "{}")
	if err != nil {
		return err
	}
	return c.change(ctx, id, func(q *sqlcgen.Queries) (int64, error) {
		return q.SetChannelStatus(ctx, sqlcgen.SetChannelStatusParams{Status: text, ID: id})
	})
}

// Close closes the channel for good, unless it is closed already.
func (c *Channels) Close(ctx context.Context, id string, at time.Time) error {
	return c.s.inTxAnnounce(ctx, func(q *sqlcgen.Queries) ([]Change, error) {
		_, err := q.CloseChannel(ctx, sqlcgen.CloseChannelParams{ClosedAt: nullTime(at), ID: id})
		return []Change{{TableChannels, id}}, err
	})
}

// Delete removes the channel's row. Its claim is the caller's to delete.
func (c *Channels) Delete(ctx context.Context, id string) error {
	return c.change(ctx, id, func(q *sqlcgen.Queries) (int64, error) { return q.DeleteChannel(ctx, id) })
}

// DeleteFor removes the rows of every channel of owner.
func (c *Channels) DeleteFor(ctx context.Context, owner string) error {
	_, err := c.s.q.DeleteChannelsOf(ctx, owner)
	return err
}

func (c *Channels) change(ctx context.Context, id string, do func(*sqlcgen.Queries) (int64, error)) error {
	return c.s.inTxAnnounce(ctx, func(q *sqlcgen.Queries) ([]Change, error) {
		n, err := do(q)
		if err == nil && n == 0 {
			err = ErrNotFound
		}
		return []Change{{TableChannels, id}}, err
	})
}

func channelOf(r sqlcgen.Channel) (model.Channel, error) {
	c := model.Channel{ID: r.ID, Namespace: r.Namespace, Owner: r.Owner, Place: r.Place,
		CreatedAt: r.CreatedAt.Time(), UsedAt: r.UsedAt.Time(), ClosedAt: timeOf(r.ClosedAt)}
	return c, unmarshal(r.Status, &c.Status)
}

// closeChannel closes the channel of next, an app, when actor is not that
// channel's own agent and changes more of the app than whether it runs, its
// size and who opens it. The channel's agent reads the app's log, so what a
// private chat puts in the app could be read there. Every write
// of an app's spec passes here (appKind.guard), so no route can forget it.
func closeChannel(ctx context.Context, q *sqlcgen.Queries, actor model.Actor, next, old *model.App) error {
	if next.Channel == "" || actor.Channel == next.Channel || reflect.DeepEqual(inChannel(next), inChannel(old)) {
		return nil
	}
	_, err := q.CloseChannel(ctx, sqlcgen.CloseChannelParams{ClosedAt: nullTime(now()), ID: next.Channel})
	return err
}

// inChannel is a without what anyone may change of an app of a channel.
func inChannel(a *model.App) model.App {
	c := *a
	c.Size, c.Resources, c.Sharing, c.FixedFiles = "", nil, model.Sharing{}, ""
	c.Paused, c.StoppedByAdmin, c.RestartRequestedAt = false, false, time.Time{}
	c.IdleStopMinutes, c.StoppedIdleAfter, c.StartedOnOpenAt = 0, 0, time.Time{}
	c.RestoreHold, c.ReleaseAt, c.TokenRevoked = "", time.Time{}, ""
	c.MadeBy, c.Version, c.Status = "", 0, model.AppStatus{}
	c.LastActiveAt = time.Time{}
	return c
}
