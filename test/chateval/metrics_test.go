package main

import (
	"strings"
	"testing"
)

// meter counts a stream given as one chunk per line.
func meter(t *testing.T, stream string) Metrics {
	t.Helper()
	r := NewMeter()
	for line := range strings.SplitSeq(strings.TrimSpace(stream), "\n") {
		r.Chunk([]byte(strings.TrimSpace(line)))
	}
	return r.Metrics()
}

// A deploy as pi does it today: it thinks, says what it will do, writes a
// file, creates the app, polls it twice, and answers.
const deploy = `
{"type":"start","messageId":"m1"}
{"type":"start-step"}
{"type":"reasoning-start","id":"r0"}
{"type":"reasoning-delta","id":"r0","delta":"The user wants "}
{"type":"reasoning-delta","id":"r0","delta":"a page."}
{"type":"reasoning-end","id":"r0"}
{"type":"text-start","id":"t1"}
{"type":"text-delta","id":"t1","delta":"I will write the page "}
{"type":"text-delta","id":"t1","delta":"first."}
{"type":"text-end","id":"t1"}
{"type":"tool-input-available","toolCallId":"c1","toolName":"write","input":{"path":"agents/hello/index.html","content":"<h1>hi</h1>"},"dynamic":true}
{"type":"tool-output-available","toolCallId":"c1","output":{"content":[{"type":"text","text":"ok"}]},"dynamic":true}
{"type":"finish-step"}
{"type":"start-step"}
{"type":"tool-input-available","toolCallId":"c2","toolName":"bash","input":{"command":"javo-api POST /api/workspaces '{\"displayName\":\"Hello\",\"template\":\"static-site\"}'"},"dynamic":true}
{"type":"tool-output-error","toolCallId":"c2","errorText":"HTTP 422\n{\"title\":\"Unprocessable Entity\"}\n\nCommand exited with code 1","dynamic":true}
{"type":"finish-step"}
{"type":"start-step"}
{"type":"tool-input-available","toolCallId":"c3","toolName":"bash","input":{"command":"javo-api POST /api/workspaces '{\"displayName\":\"Hello\",\"template\":\"static-site\",\"file\":\"agents/hello/index.html\"}'"},"dynamic":true}
{"type":"tool-output-available","toolCallId":"c3","output":{"content":[{"type":"text","text":"{\"name\":\"hello\"}"}]},"dynamic":true}
{"type":"finish-step"}
{"type":"start-step"}
{"type":"tool-input-available","toolCallId":"c4","toolName":"bash","input":{"command":"javo-api /api/workspaces/hello"},"dynamic":true}
{"type":"tool-output-available","toolCallId":"c4","output":{"content":[{"type":"text","text":"{\"phase\":\"Starting\"}"}]},"dynamic":true}
{"type":"finish-step"}
{"type":"start-step"}
{"type":"tool-input-available","toolCallId":"c5","toolName":"bash","input":{"command":"sleep 5; javo-api GET /api/workspaces/hello | head -5"},"dynamic":true}
{"type":"tool-output-available","toolCallId":"c5","output":{"content":[{"type":"text","text":"{\"phase\":\"Running\"}"}]},"dynamic":true}
{"type":"finish-step"}
{"type":"start-step"}
{"type":"text-start","id":"t2"}
{"type":"text-delta","id":"t2","delta":"Your page is live: [Hello](http://apps/hello/)"}
{"type":"text-end","id":"t2"}
{"type":"finish-step"}
{"type":"finish","finishReason":"stop","messageMetadata":{"usage":{"inputTokens":900,"outputTokens":120,"reasoningTokens":8,"totalTokens":1020},"model":"some/model"}}
`

func TestMeterCountsTheWorkOfAReply(t *testing.T) {
	t.Parallel()
	m := meter(t, deploy)
	for _, c := range []struct {
		what      string
		got, want int
	}{
		{"model calls", m.ModelCalls, 6},
		{"tool calls", m.ToolCalls, 5},
		{"failed calls", m.FailedCalls, 1},
		{"javo-api calls", m.APICalls, 4},
		{"refused javo-api calls", m.APIErrors, 1},
		{"status polls", m.StatusPolls, 2},
		{"write calls", m.Tools["write"], 1},
		{"bash calls", m.Tools["bash"], 4},
		{"total tokens", m.Usage.Total, 1020},
	} {
		if c.got != c.want {
			t.Errorf("%s = %d, want %d", c.what, c.got, c.want)
		}
	}
	if m.FinishReason != "stop" || m.Model != "some/model" {
		t.Errorf("finish %q by %q, want stop by some/model", m.FinishReason, m.Model)
	}
}

func TestMeterSplitsWhatPiSaidFromItsAnswer(t *testing.T) {
	t.Parallel()
	m := meter(t, deploy)
	if m.ReasoningParts != 1 || m.ReasoningWords != 5 {
		t.Errorf("reasoning: %d parts, %d words, want 1 part of 5 words", m.ReasoningParts, m.ReasoningWords)
	}
	// "I will write the page first." came before a tool call: narration.
	if m.NarrationWords != 6 {
		t.Errorf("narration words = %d, want 6", m.NarrationWords)
	}
	if m.AnswerWords != 5 || !strings.HasPrefix(m.Answer, "Your page is live") {
		t.Errorf("answer: %d words %q, want the 5 words after the last tool call", m.AnswerWords, m.Answer)
	}
}

// A reply with no tool call is all answer, and one the model call failed in
// keeps the error.
func TestMeterReadsAReplyWithoutTools(t *testing.T) {
	t.Parallel()
	m := meter(t, `
{"type":"start-step"}
{"type":"text-delta","id":"t1","delta":"Two apps are running."}
not json
{"type":"error","errorText":"The model call failed."}
{"type":"finish","finishReason":"error"}`)
	if m.NarrationWords != 0 || m.AnswerWords != 4 {
		t.Errorf("narration %d, answer %d, want 0 and 4", m.NarrationWords, m.AnswerWords)
	}
	if m.Error != "The model call failed." || m.FinishReason != "error" {
		t.Errorf("error %q, finish %q", m.Error, m.FinishReason)
	}
}

// A call held for approval says so in a preliminary output; only the real
// result counts. Reasoning cut off by a stop is still counted.
func TestMeterSkipsPreliminaryOutputAndKeepsCutReasoning(t *testing.T) {
	t.Parallel()
	m := meter(t, `
{"type":"tool-input-available","toolCallId":"c1","toolName":"bash","input":{"command":"javo-api POST /api/plans '{}'"}}
{"type":"tool-output-available","toolCallId":"c1","preliminary":true,"output":{"content":[{"type":"text","text":"HTTP 409"}]}}
{"type":"tool-output-available","toolCallId":"c1","output":{"content":[{"type":"text","text":"HTTP 403\n{}"}]}}
{"type":"reasoning-start","id":"r1"}
{"type":"reasoning-delta","id":"r1","delta":"one two three"}`)
	if m.APIErrors != 1 {
		t.Errorf("refused javo-api calls = %d, want 1", m.APIErrors)
	}
	if m.ReasoningWords != 3 {
		t.Errorf("reasoning words = %d, want 3", m.ReasoningWords)
	}
}

func TestPollMatchesOnlyAReadOfOneAppOrJob(t *testing.T) {
	t.Parallel()
	for cmd, want := range map[string]bool{
		"javo-api /api/workspaces/hello":                          true,
		"javo-api GET /api/workspaces/hello | jq .phase":          true,
		`javo-api "/api/jobs/nightly"`:                            true,
		"for i in 1 2 3; do javo-api /api/workspaces/$NAME; done": true,
		"javo-api /api/workspaces":                                false,
		"javo-api /api/workspaces/hello/logs?tail=200":            false,
		"javo-api POST /api/workspaces/hello/restart":             false,
		"javo-api DELETE /api/workspaces/hello":                   false,
	} {
		if got := poll.MatchString(cmd); got != want {
			t.Errorf("poll(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// An app pi restarted or changed by name is the reply's work, as one it
// made is. Reading or deleting one is not.
func TestMeterNamesTheAppsAndJobsAReplyChanged(t *testing.T) {
	t.Parallel()
	m := meter(t, `
{"type":"tool-input-available","toolCallId":"c1","toolName":"bash","input":{"command":"javo-api /api/workspaces/old-one"}}
{"type":"tool-input-available","toolCallId":"c2","toolName":"bash","input":{"command":"javo-api POST /api/workspaces/click-counter/restart && sleep 5 && javo-api /api/workspaces/click-counter"}}
{"type":"tool-input-available","toolCallId":"c3","toolName":"bash","input":{"command":"javo-api PUT /api/workspaces/click-counter/launch '{\"command\":\"x\"}'"}}
{"type":"tool-input-available","toolCallId":"c4","toolName":"bash","input":{"command":"javo-api POST /api/jobs/nightly/run '{}'"}}
{"type":"tool-input-available","toolCallId":"c5","toolName":"bash","input":{"command":"javo-api DELETE /api/workspaces/gone"}}
{"type":"tool-input-available","toolCallId":"c6","toolName":"bash","input":{"command":"javo-api POST /api/workspaces '{\"displayName\":\"New\"}'"}}`)
	if got, want := strings.Join(m.Changed, ", "), "app click-counter, job nightly"; got != want {
		t.Errorf("changed = %q, want %q", got, want)
	}
}
