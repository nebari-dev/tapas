package model

import (
	"time"

	"github.com/nebari-dev/javo/internal/naming"
)

// Channel is where a person's agent works for one Slack channel, whose
// answers everyone there reads: volumes of its own instead of the person's
// home, the app that answers there (a template of KindChannel) and the apps
// that one made. All of them name it (App.Channel).
type Channel struct {
	ID        string
	Namespace string
	// Owner is the person's name.
	Owner string
	// Place names the Slack channel: its workspace and its id.
	Place string
	// Status is that of its volumes, as a home's.
	Status HomeStatus
	// CreatedAt orders lists; UsedAt is when it was last asked something.
	CreatedAt, UsedAt time.Time
	// ClosedAt is when something private could have got in; zero: it has
	// not. A closed one is never shown in the channel again.
	ClosedAt time.Time
}

// Closed reports whether something private could have got into c.
func (c *Channel) Closed() bool { return !c.ClosedAt.IsZero() }

// ChannelFolders are the folders at the top of the home that hold the apps
// made in a channel: where its agent starts, and what a template's sample is
// copied to.
var ChannelFolders = []string{"projects", "samples"}

// Ready reports whether c's volumes can be mounted.
func (c *Channel) Ready() bool { return c.Status.Channel != nil && c.Status.Channel.Ready }

// Folders are the folders at the top of the home that are on Work.
func (c *Channel) Folders() []string {
	if c.Status.Channel == nil {
		return ChannelFolders
	}
	return c.Status.Channel.Folders
}

// Home is the volume with what is private to the agent that works for c, as a
// home is given to an app: it stands where others have their owner's. Its
// claim always has a name, since a home without one is taken to be the
// owner's (podstorage.Build).
func (c *Channel) Home() Home { return c.volume(naming.ChannelPrivateClaimName(c.ID)) }

// Work is the volume with the folders of the apps made in c, as Home. The
// agent has them in its home, and each app its own.
func (c *Channel) Work() Home { return c.volume(naming.ChannelClaimName(c.ID)) }

func (c *Channel) volume(claim string) Home {
	h := Home{ID: c.ID, Namespace: c.Namespace, Spec: HomeSpec{Owner: c.Owner}, Status: c.Status}
	h.Status.ClaimName, h.Status.Prepared = claim, c.Ready()
	return h
}

// KindChannel is the kind of the template of the app that answers in a
// Slack channel.
const KindChannel = "channel"
