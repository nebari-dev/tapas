// Package status derives the outcome of one job run from what an executor
// saw of it. The functions are pure; the reconciler supplies the state.
package status

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/jobs/runspec"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/pixienv"
	"github.com/nebari-dev/javo/internal/reasons"
	podstatus "github.com/nebari-dev/javo/internal/status"
	"github.com/nebari-dev/javo/internal/workload"
)

const (
	// envRun is the variable a run's spec is started with.
	envRun          = "JAVO_RUN"
	maxMessageBytes = 1024
	// maxOutputs and maxOutputBytes bound the output files kept per run.
	maxOutputs     = 8
	maxOutputBytes = 255
	// maxParameterBytes bounds the names and values kept per run. It covers
	// the largest job the API accepts (32 parameters, 64-byte names,
	// 1024-byte values).
	maxParameterBytes = 32 * (64 + 1024)
)

// stuckCodes are the pod problems worth showing on a run that is still
// active; other pod codes are about apps, not runs.
var stuckCodes = []reasons.Code{reasons.NoCapacity, reasons.HomeBusy, reasons.ImagePullFailed}

// EmittedReasons lists the reason codes DeriveRun and WithRefusals can
// return, so the catalog test can require copy for each. Codes the runner
// writes into the termination message come from the runner, not from here.
func EmittedReasons() []string {
	out := []string{string(reasons.Succeeded), string(reasons.Running), string(reasons.RunTimedOut),
		string(reasons.RunOutOfMemory), string(reasons.RunLost), string(reasons.RunInstallFailed), string(reasons.RunCancelled),
		string(reasons.ConnectorCallRefused), string(reasons.ConnectorNotConnected), string(reasons.OwnerSignInNeeded)}
	for _, c := range stuckCodes {
		out = append(out, string(c))
	}
	return out
}

// Termination is the one-line JSON the runner leaves in the container's
// termination message. The runner writes it and DeriveRun reads it.
type Termination struct {
	Reason     string `json:"reason"`
	Message    string `json:"message"`
	OutputPath string `json:"outputPath"`
	// Outputs are the engine's files, relative to OutputPath.
	Outputs []string `json:"outputs,omitempty"`
}

// DeriveRun is the record of one run an executor reported (the row id is
// left for the caller). It never fails: whatever the platform shows maps to
// some outcome, with Lost when it shows nothing usable.
func DeriveRun(st *workload.State) model.Run {
	seen := st.Run
	run := model.Run{Handle: seen.Handle, Trigger: "schedule", StartTime: seen.Started, ScheduledTime: seen.Slot, Slot: seen.Slot}
	if seen.Manual {
		run.Trigger = "manual"
	}

	run.Parameters = runParameters(seen.Env[envRun])
	term := readTermination(seen.Message)
	if term != nil {
		run.OutputPath = term.OutputPath
		run.Outputs = runOutputs(term.Outputs)
	}

	switch {
	case seen.Done && seen.Succeeded:
		run.Outcome, run.Reason = "Succeeded", string(reasons.Succeeded)
		run.FinishTime = seen.Finished
	case seen.Done && seen.Stopped:
		run.Outcome, run.Reason = "Cancelled", string(reasons.RunCancelled)
		run.FinishTime = seen.Finished
	case seen.Done:
		run.FinishTime = seen.Finished
		run.Outcome, run.Reason, run.Message = failure(seen, term)
	default:
		run.Outcome, run.Reason = "Running", string(reasons.Running)
		if slices.Contains(stuckCodes, st.Code) {
			run.Reason, run.Message = string(st.Code), strings.Join(st.Evidence, "\n")
		}
	}
	run.Message = podstatus.CapMessage([]string{run.Message}, 1, maxMessageBytes)
	return run
}

// WithRefusals is run (as DeriveRun made it) with the connector calls Tapas
// refused in its last attempt applied: a run that succeeded, or failed on
// its own, is Failed with the first refusal's reason and message, whatever
// its exit code. The first refusal is the one with the earliest At; of
// refusals at the same time, the one earliest in lastAttempt (the store's
// row order). A run not yet finished, and one that was cancelled, timed
// out, lost or out of memory, keeps its own outcome. The caller passes only
// the last attempt's refusals: an earlier attempt's do not count.
func WithRefusals(run model.Run, lastAttempt []model.RunRefusal) model.Run {
	if len(lastAttempt) == 0 || !refusable(run) {
		return run
	}
	// MinFunc returns the first of equal elements, so ties keep row order.
	first := slices.MinFunc(lastAttempt, func(a, b model.RunRefusal) int { return a.At.Compare(b.At) })
	run.Outcome, run.Reason = model.RunOutcomeFailed, first.Reason
	run.Message = podstatus.CapMessage([]string{first.Message}, 1, maxMessageBytes)
	return run
}

// refusable reports whether a refusal decides run's outcome: it finished
// with the result of its own code (succeeded, or failed other than for
// memory).
func refusable(run model.Run) bool {
	switch run.Outcome {
	case model.RunOutcomeSucceeded:
		return true
	case model.RunOutcomeFailed:
		return run.Reason != string(reasons.RunOutOfMemory)
	}
	return false
}

// runParameters are the inputs the run was started with: the Params of the
// shared JAVO_RUN spec.
func runParameters(raw string) map[string]string {
	var spec runspec.Spec
	if json.Unmarshal([]byte(raw), &spec) != nil || len(spec.Params) == 0 {
		return nil
	}
	out := make(map[string]string, len(spec.Params))
	size := 0
	for _, p := range spec.Params {
		out[p.Name] = p.Value
		size += len(p.Name) + len(p.Value)
	}
	if size > maxParameterBytes {
		return nil // too large to keep; the run's own params.yaml still has them
	}
	return out
}

// runOutputs keeps the output files that are plain paths inside the run
// folder. The user's code can write the termination message, so nothing
// else is believed.
func runOutputs(names []string) []string {
	var out []string
	for _, n := range names {
		if len(out) == maxOutputs {
			break
		}
		if len(n) <= maxOutputBytes && filepath.IsLocal(n) {
			out = append(out, n)
		}
	}
	return out
}

// failure turns a run that ended badly into outcome, reason and message.
func failure(seen *workload.RunState, term *Termination) (outcome, reason, message string) {
	if seen.TimedOut {
		return "TimedOut", string(reasons.RunTimedOut), timedOutMessage(seen)
	}
	if seen.OutOfMemory {
		return "Failed", string(reasons.RunOutOfMemory),
			"The run was stopped for using more memory than it is allowed."
	}
	// The user's own code can write the termination log, so only a catalog
	// reason that names a failure is believed.
	if term != nil && failureReason(term.Reason) {
		return "Failed", term.Reason, term.Message
	}
	if f := seen.Step; f != nil && f.Unit == pixienv.InstallContainer && f.Exit > 0 {
		return "Failed", string(reasons.RunInstallFailed), installMessage(f.Said)
	}
	if seen.Attempts == 0 {
		return "Lost", string(reasons.RunLost), "The run's machine went away before it reported a result."
	}
	if seen.Why != "" {
		// What the executor saw of it: a unit that did not start, a step
		// that failed before the runner ran.
		return "Lost", string(reasons.RunLost), "The run stopped without reporting a result: " + seen.Why + "."
	}
	return "Lost", string(reasons.RunLost), "The run stopped without reporting a result."
}

// installMessage says the packages could not be installed, with the end
// of what the install said (pixi's error ends with why), cut to fit the
// run's message.
func installMessage(said string) string {
	const lead = "The packages could not be installed. pixi said:\n"
	said = strings.TrimSpace(said)
	if said == "" {
		return strings.TrimSuffix(lead, " pixi said:\n")
	}
	if room := maxMessageBytes - len(lead) - len("..."); len(said) > room {
		cut := len(said) - room
		for cut < len(said) && !utf8.RuneStart(said[cut]) {
			cut++
		}
		said = "..." + said[cut:]
	}
	return lead + said
}

func failureReason(code string) bool {
	if _, ok := reasons.Lookup(reasons.Code(code)); !ok {
		return false
	}
	return code != string(reasons.Succeeded) && code != string(reasons.Running)
}

// timedOutMessage says how long the limit was and how much of it passed
// before the run was given a machine.
func timedOutMessage(seen *workload.RunState) string {
	if seen.Timeout == 0 {
		return "Stopped at its time limit."
	}
	msg := "Stopped after " + humanDuration(seen.Timeout)
	if mins := int(seen.Waited.Minutes()); mins > 0 {
		msg += fmt.Sprintf(" (%d min of it waiting for a machine)", mins)
	}
	return msg
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return fmt.Sprintf("%d h", d/time.Hour)
	case d >= time.Minute && d%time.Minute == 0:
		return fmt.Sprintf("%d min", d/time.Minute)
	}
	return d.String()
}

func readTermination(raw string) *Termination {
	if raw == "" {
		return nil
	}
	var m Termination
	if json.Unmarshal([]byte(raw), &m) != nil {
		return nil
	}
	return &m
}
