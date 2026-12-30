package model

import (
	"time"

	"github.com/nebari-dev/javo/internal/naming"
)

// Channel is where a person's agent works for one Slack channel, whose
// answers everyone there reads: a volume of its own instead of the
// person's home, the app that answers there (a template of KindChannel) and
// the apps that one made. All of them name it (App.Channel).
type Channel struct {
	ID        string
	Namespace string
	// Owner is the person's name.
	Owner string
	// Place names the Slack channel: its workspace and its id.
	Place string
	// Status is that of its volume, as a home's.
	Status HomeStatus
	// CreatedAt orders lists; UsedAt is when it was last asked something.
	CreatedAt, UsedAt time.Time
	// ClosedAt is when something private could have got in; zero: it has
	// not. A closed one is never shown in the channel again.
	ClosedAt time.Time
}

// Closed reports whether something private could have got into c.
func (c *Channel) Closed() bool { return !c.ClosedAt.IsZero() }

// Home is c's volume as a home is given to an app: it stands where others
// have their owner's. Its claim always has a name, since a home without one
// is taken to be the owner's (podstorage.Build).
func (c *Channel) Home() Home {
	h := Home{ID: c.ID, Namespace: c.Namespace, Spec: HomeSpec{Owner: c.Owner}, Status: c.Status}
	if h.Status.ClaimName == "" {
		h.Status.ClaimName = naming.ChannelClaimName(c.ID)
	}
	return h
}

// KindChannel is the kind of the template of the app that answers in a
// Slack channel.
const KindChannel = "channel"
