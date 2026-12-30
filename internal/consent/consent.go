// Package consent is the one place that decides whether a change an agent
// asks for is made at once or waits for its person to approve it. It
// decides from what the change is and whom it affects, as the platform
// knows them, never from what the agent says of it. A change not on the
// list, and one whose effect is not known, waits.
package consent

import "github.com/nebari-dev/javo/internal/actions"

// Asker is who asks for a change, from the verified credential.
type Asker struct {
	// OwnAgent is a coding agent's own app that only the person opens, with
	// a token that may write. Anyone else (a personal token, a job, another
	// app, the browser) proposes and waits, as before.
	OwnAgent bool
}

// Change is what the platform knows of a change. Every field left false is
// "no, or not known", which never lets a change through.
type Change struct {
	// Action is the catalog action (internal/actions).
	Action string
	// OwnApp is true when the app is the asking person's own.
	OwnApp bool
	// OnlyPerson is true when nobody but the person is affected: nobody
	// else can open the app, or the call reaches nobody else (ReachOf).
	OnlyPerson bool
	// NoCredentials is true when the app runs with none of the person's
	// secrets and no token that acts as them.
	NoCredentials bool
	// OwnWork is true when the code put live is the person's own draft, not
	// an editor's, which the person has yet to look at.
	OwnWork bool
}

// atOnce are the changes made without asking, each while its condition
// holds. Any action not here asks.
var atOnce = map[string]func(Change) bool{
	actions.CreateApp: func(c Change) bool { return c.OwnApp && c.NoCredentials },
	// New code in an app that holds a secret could read the secret.
	actions.PublishDraft:  func(c Change) bool { return c.OwnApp && c.NoCredentials && c.OwnWork },
	actions.Start:         func(c Change) bool { return c.OwnApp },
	actions.Restart:       func(c Change) bool { return c.OwnApp },
	actions.Resize:        func(c Change) bool { return c.OwnApp },
	actions.Stop:          func(c Change) bool { return c.OwnApp && c.OnlyPerson },
	actions.ConnectorCall: func(c Change) bool { return c.OnlyPerson },
}

// AtOnce reports whether c, asked for by by, is made at once; false waits
// for the person. An admin's policy on connectors is asked besides, and
// wins.
func AtOnce(by Asker, c Change) bool {
	ok := atOnce[c.Action]
	return by.OwnAgent && ok != nil && ok(c)
}
