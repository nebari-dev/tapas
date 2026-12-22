package workload

import "time"

// What a run was doing at a Moment.
const (
	// StageQueued: asked for, not yet started by Tapas.
	StageQueued = "queued"
	// StageWaiting: waiting for room, on a machine or under a limit.
	StageWaiting = "waiting"
	// StageStarting: started, getting a machine and its files ready.
	StageStarting = "starting"
	// StagePulling: downloading an image.
	StagePulling = "pulling"
	// StageInstalling: installing the run's packages.
	StageInstalling = "installing"
	// StageRunning: the run's own command runs.
	StageRunning = "running"
	// StageFinished, StageFailed and StageStopped: how it ended.
	StageFinished = "finished"
	StageFailed   = "failed"
	StageStopped  = "stopped"
)

// Moment is one thing that happened to a run, in Tapas's words: a step it
// went through (with its end once it is over) or something the platform
// reported about it.
type Moment struct {
	// Key names the moment the same way on every read.
	Key string
	// Stage is what the run was doing: one of the Stage constants.
	Stage string
	// At is when it began, Until when it ended: zero for a point in time,
	// or for a step still going.
	At, Until time.Time
	// Text says what happened in plain words. Detail is the platform's own
	// words for it, as it gave them: untrusted text.
	Text   string
	Detail string
	// Problem marks something that went wrong, even if the run went on.
	Problem bool
}
