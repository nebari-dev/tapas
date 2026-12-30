package slackbot

import "time"

// Every is what the tests outside the package check by itself.
var (
	Every    = everyTick
	NoteHead = func(took time.Duration) string { return noteHead(0, took) }
)
