package slackbot

import "github.com/nebari-dev/javo/internal/actions"

// Every is what the tests outside the package check by itself.
var (
	Every    = everyTick
	NoteHead = noteHead
	JobTitle = jobTitle
)

// JobText is what a card shows of a job, without its styles.
func JobText(pl actions.Planned) (text, why string) {
	shown, why := jobText(pl)
	return shown.String(), why
}

// ChangesText is what a card shows of any change, without its styles.
func ChangesText(pl actions.Planned) (text, why string) {
	shown, why := changesText(pl)
	return shown.String(), why
}
