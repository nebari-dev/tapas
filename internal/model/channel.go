package model

import "time"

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

// KindChannel is the kind of the template of the app that answers in a
// Slack channel.
const KindChannel = "channel"
