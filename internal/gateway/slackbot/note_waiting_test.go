package slackbot

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/gateway/chat"
)

func TestWaitingEndsWhenTheAnswerWaitsOnSomethingElse(t *testing.T) {
	s := &status{}
	s.set(chat.Step{Waiting: true})
	for _, at := range []chat.Stage{chat.StageAway, chat.StagePassing, chat.StageReading} {
		s.stage(at)
	}
	b, _ := json.Marshal(s.note(1).blocks)
	if strings.Contains(string(b), "approve or deny") {
		t.Errorf("shows %s", b)
	}
}
