package status

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/pixienv"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/workload"
)

func TestEmittedReasonsAreCataloged(t *testing.T) {
	for _, c := range EmittedReasons() {
		if _, ok := reasons.Lookup(reasons.Code(c)); !ok {
			t.Errorf("%s emitted but missing from the catalog", c)
		}
	}
}

// A run that ended without a result its runner wrote is Lost, and says
// what the executor saw of its last attempt when it saw something. On
// Kubernetes, which says nothing more, the words stay as they were.
func TestALostRunSaysWhatTheExecutorSaw(t *testing.T) {
	ended := workload.RunState{Done: true, Attempts: 1}
	plain := DeriveRun(&workload.State{Run: &ended})
	if plain.Outcome != "Lost" || plain.Message != "The run stopped without reporting a result." {
		t.Fatalf("with nothing seen: %+v", plain)
	}
	ended.Why = "unit runner-install did not start: no such image"
	seen := DeriveRun(&workload.State{Run: &ended})
	if seen.Outcome != "Lost" || seen.Reason != string(reasons.RunLost) || !strings.Contains(seen.Message, ended.Why) {
		t.Fatalf("with a failure seen: %+v", seen)
	}
}

// A run whose package install failed is Failed as an install failure with
// the end of what the install said, which is where pixi says why; a
// runner's own result still wins.
func TestARunWhoseInstallFailedIsAnInstallFailure(t *testing.T) {
	said := strings.Repeat("  │ a line of pixi's error\n", 100) + "  ╰─▶ dns error"
	ended := workload.RunState{Done: true, Attempts: 1, Why: "unit env-install exited with code 1",
		Step: &workload.StepFailure{Unit: pixienv.InstallContainer, Exit: 1, Said: said}}
	run := DeriveRun(&workload.State{Run: &ended})
	if run.Outcome != model.RunOutcomeFailed || run.Reason != string(reasons.RunInstallFailed) {
		t.Fatalf("run %+v", run)
	}
	if !strings.HasPrefix(run.Message, "The packages could not be installed") || !strings.HasSuffix(run.Message, "dns error") || len(run.Message) > maxMessageBytes {
		t.Errorf("message of %d bytes: %q", len(run.Message), run.Message)
	}

	ended.Message = `{"reason":"CommandFailed","message":"exit 1"}`
	if run := DeriveRun(&workload.State{Run: &ended}); run.Reason != string(reasons.CommandFailed) {
		t.Errorf("with the runner's result: %+v", run)
	}
}

// A refused connector call in a run's last attempt fails the run with that
// refusal's reason and message, whatever its exit code; a run that was
// cancelled, timed out, lost or out of memory keeps its own reason, and a run
// with no refusals is what DeriveRun made of it (spec test row "Run outcome").
func TestARefusedCallInTheLastAttemptFailsTheRun(t *testing.T) {
	at := time.Date(2026, 12, 8, 9, 0, 0, 0, time.UTC)
	notConnected := model.RunRefusal{RunID: "r1", Attempt: "pod-b", At: at, Reason: string(reasons.ConnectorNotConnected),
		Tool: "slack.post", Message: "The call to slack.post was not made: the owner has not connected Slack."}
	notListed := model.RunRefusal{RunID: "r1", Attempt: "pod-b", At: at.Add(time.Second), Reason: string(reasons.ConnectorCallRefused),
		Tool: "gmail.send", Message: "The call to gmail.send was not made: it is not on the job's list."}
	signIn := model.RunRefusal{RunID: "r1", Attempt: "pod-b", At: at, Reason: string(reasons.OwnerSignInNeeded),
		Message: "Sign in again."}

	exited0 := workload.RunState{Done: true, Succeeded: true, Attempts: 1, Attempt: "pod-b"}
	exited1 := workload.RunState{Done: true, Attempts: 1, Attempt: "pod-b",
		Message: `{"reason":"CommandFailed","message":"exit status 1","outputPath":"jobs/nightly/run"}`}
	cancelled := workload.RunState{Done: true, Stopped: true, Attempts: 1, Attempt: "pod-b"}
	timedOut := workload.RunState{Done: true, TimedOut: true, Attempts: 1, Attempt: "pod-b"}
	lost := workload.RunState{Done: true, Attempts: 0}
	outOfMemory := workload.RunState{Done: true, OutOfMemory: true, Attempts: 1, Attempt: "pod-b"}
	running := workload.RunState{Attempts: 1, Attempt: "pod-b"}

	tests := []struct {
		name        string
		seen        workload.RunState
		refusals    []model.RunRefusal
		wantOutcome string
		wantReason  string
		wantMessage string // "" keeps DeriveRun's message
	}{
		{"exit 0 with a refusal fails", exited0, []model.RunRefusal{notConnected}, "Failed", string(reasons.ConnectorNotConnected), notConnected.Message},
		{"exit 1 with a refusal fails with the refusal's reason", exited1, []model.RunRefusal{notListed}, "Failed", string(reasons.ConnectorCallRefused), notListed.Message},
		{"the earliest refusal decides", exited0, []model.RunRefusal{notListed, notConnected}, "Failed", string(reasons.ConnectorNotConnected), notConnected.Message},
		{"refusals at the same time: the first row decides", exited0, []model.RunRefusal{signIn, notConnected}, "Failed", string(reasons.OwnerSignInNeeded), signIn.Message},
		{"cancelled keeps its reason", cancelled, []model.RunRefusal{notListed}, "Cancelled", string(reasons.RunCancelled), ""},
		{"timed out keeps its reason", timedOut, []model.RunRefusal{notListed}, "TimedOut", string(reasons.RunTimedOut), ""},
		{"lost keeps its reason", lost, []model.RunRefusal{notListed}, "Lost", string(reasons.RunLost), ""},
		{"out of memory keeps its reason", outOfMemory, []model.RunRefusal{notListed}, "Failed", string(reasons.RunOutOfMemory), ""},
		{"a running run is not finished yet", running, []model.RunRefusal{notListed}, "Running", string(reasons.Running), ""},
		{"exit 0 with no refusals succeeds", exited0, nil, "Succeeded", string(reasons.Succeeded), ""},
		{"exit 1 with no refusals keeps its failure", exited1, nil, "Failed", string(reasons.CommandFailed), ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			seen := tt.seen
			derived := DeriveRun(&workload.State{Run: &seen})
			got := WithRefusals(derived, tt.refusals)
			want := derived
			want.Outcome, want.Reason = tt.wantOutcome, tt.wantReason
			if tt.wantMessage != "" {
				want.Message = tt.wantMessage
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("WithRefusals =\n %+v\nwant\n %+v", got, want)
			}
		})
	}
}

// The refusal's message is the run's, cut as DeriveRun cuts any message.
func TestARefusalsMessageIsCappedOnTheRun(t *testing.T) {
	seen := workload.RunState{Done: true, Succeeded: true, Attempts: 1, Attempt: "pod-b"}
	long := strings.Repeat("x", 4*maxMessageBytes)
	got := WithRefusals(DeriveRun(&workload.State{Run: &seen}),
		[]model.RunRefusal{{Reason: string(reasons.ConnectorCallRefused), Tool: "gmail.send", Message: long}})
	if len(got.Message) > maxMessageBytes || got.Message == "" {
		t.Fatalf("message of %d bytes, want 1 to %d", len(got.Message), maxMessageBytes)
	}
}

func TestTheRefusalReasonsAreEmitted(t *testing.T) {
	for _, c := range []reasons.Code{reasons.ConnectorCallRefused, reasons.ConnectorNotConnected, reasons.OwnerSignInNeeded} {
		if !slices.Contains(EmittedReasons(), string(c)) {
			t.Errorf("%s missing from EmittedReasons", c)
		}
	}
}
