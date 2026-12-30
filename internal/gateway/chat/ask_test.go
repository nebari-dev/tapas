package chat

import (
	"errors"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/chatbridge"
)

func sse(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return b.String()
}

// A reply read to its end is its text, each text part a paragraph, and the
// plans its tool calls wait on, each once and as soon as it is seen.
func TestCollectReadsAReplysTextAndPlans(t *testing.T) {
	approval := func(id string, held bool) string {
		h := ""
		if held {
			h = `,"preliminary":true`
		}
		return `{"type":"tool-output-available","toolCallId":"c1","output":{}` + h + `,"toolMetadata":{"tapas":{"kind":"approval","planId":"` + id + `"}}}`
	}
	stream := sse(
		`{"type":"start"}`,
		`{"type":"text-start","id":"t1"}`, `{"type":"text-delta","id":"t1","delta":"Stopping "}`, `{"type":"text-delta","id":"t1","delta":"sales."}`, `{"type":"text-end","id":"t1"}`,
		`{"type":"reasoning-delta","id":"r1","delta":"hidden thoughts"}`,
		approval("Pq_1-x", true), approval("Pq_1-x", false), approval("../x", false),
		`{"type":"tool-output-available","toolCallId":"c2","toolMetadata":{"tapas":{"kind":"denied","planId":"p-2"}}}`,
		`{"type":"text-start","id":"t2"}`, `{"type":"text-delta","id":"t2","delta":"Approve it in the browser."}`, `{"type":"text-end","id":"t2"}`,
		`{"type":"finish"}`, "[DONE]",
	)
	var seen []string
	got, err := collect(strings.NewReader(stream), Watch{Plan: func(id string) { seen = append(seen, id) }})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "Stopping sales.\n\nApprove it in the browser." {
		t.Errorf("Text = %q", got.Text)
	}
	if !slices.Equal(got.Plans, []string{"Pq_1-x"}) || !slices.Equal(seen, []string{"Pq_1-x"}) {
		t.Errorf("Plans = %v, seen %v; want Pq_1-x once", got.Plans, seen)
	}
}

// A chat app streaming without end is not kept whole: the text and the
// plans read are bounded, and so are the plans announced.
func TestCollectKeepsABoundedReply(t *testing.T) {
	events := []string{`{"type":"text-start","id":"t1"}`}
	for i := range 3000 {
		events = append(events, `{"type":"text-delta","id":"t1","delta":"`+strings.Repeat("x", 100)+`"}`,
			`{"type":"tool-output-available","toolCallId":"c","toolMetadata":{"tapas":{"kind":"approval","planId":"p`+strconv.Itoa(i)+`"}}}`)
	}
	events = append(events, `{"type":"finish"}`, "[DONE]")
	announced := 0
	got, err := collect(strings.NewReader(sse(events...)), Watch{Plan: func(string) { announced++ }})
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Text) > maxText || len(got.Text) < maxText-100 || len(got.Plans) != maxPlans || announced != maxPlans {
		t.Fatalf("kept %d bytes of text and %d plans, announced %d", len(got.Text), len(got.Plans), announced)
	}
}

// A reply that ends with an error, or breaks off before its finish, is an
// error with what it said so far.
func TestCollectTellsAReplyThatDidNotFinish(t *testing.T) {
	got, err := collect(strings.NewReader(sse(`{"type":"text-delta","id":"t1","delta":"Half"}`, `{"type":"error","errorText":"model unavailable"}`, `{"type":"finish"}`, "[DONE]")), Watch{})
	if err == nil || got.Text != "Half" || got.Error != "model unavailable" {
		t.Errorf("error chunk: %+v, %v", got, err)
	}
	got, err = collect(strings.NewReader(sse(`{"type":"text-delta","id":"t1","delta":"Half"}`)), Watch{})
	if !errors.Is(err, ErrReplyBroken) || got.Text != "Half" {
		t.Errorf("broken off: %+v, %v", got, err)
	}
}

// While a reply is written, who watches hears what the agent says it is
// doing. The answer is what it says after its last step, with the files it
// sent; its reasoning and its commands are nobody's to read.
func TestCollectTakesWhatTheAgentTells(t *testing.T) {
	var steps []Step
	got, err := collect(strings.NewReader(sse(
		`{"type":"start"}`, `{"type":"reasoning-start","id":"r1"}`, `{"type":"reasoning-delta","id":"r1","delta":"**Finding the file**\n"}`,
		`{"type":"text-start","id":"t1"}`, `{"type":"text-delta","id":"t1","delta":"Let me look."}`,
		`{"type":"tool-input-start","toolCallId":"c1","toolName":"bash"}`,
		`{"type":"tool-input-available","toolCallId":"c1","toolName":"bash","title":"Drawing the plot","input":{"command":"pip install x"}}`,
		`{"type":"tool-output-available","toolCallId":"c1","output":{}}`,
		`{"type":"tool-input-available","toolCallId":"c2","toolName":"stop","input":{}}`,
		`{"type":"tool-output-available","toolCallId":"c2","preliminary":true,"toolMetadata":{"tapas":{"kind":"approval","planId":"p1"}}}`,
		`{"type":"tool-output-available","toolCallId":"c2","output":{}}`,
		`{"type":"text-start","id":"t3"}`, `{"type":"text-delta","id":"t3","delta":"Here it is."}`,
		`{"type":"tool-input-available","toolCallId":"c3","toolName":"send_files","input":{"paths":["none.svg"]}}`,
		`{"type":"tool-output-error","toolCallId":"c3","errorText":"no such file"}`,
		`{"type":"tool-input-available","toolCallId":"c4","toolName":"send_files","title":"Sending it","input":{"paths":["out/a.svg"]}}`,
		`{"type":"tool-output-available","toolCallId":"c4","output":{}}`,
		`{"type":"tool-input-available","toolCallId":"c5","toolName":"post_in_channel","input":{"text":"","place":"channel"}}`,
		`{"type":"tool-output-error","toolCallId":"c5","errorText":"no text"}`,
		`{"type":"tool-input-available","toolCallId":"c6","toolName":"post_in_channel","input":{"text":"The video","files":["a.mp4"],"place":"channel"}}`,
		`{"type":"tool-output-available","toolCallId":"c6","output":{}}`, `{"type":"finish"}`, "[DONE]")),
		Watch{Step: func(s Step) {
			if s != (Step{}) {
				steps = append(steps, s)
			}
		}})
	if want := []Step{{Doing: "Drawing the plot"}, {Waiting: true}, {Doing: "Sending it"}}; err != nil || !slices.Equal(steps, want) {
		t.Errorf("steps %+v, %v", steps, err)
	}
	if got.Text != "Here it is." || !slices.Equal(got.Files, []string{"out/a.svg"}) {
		t.Errorf("answer %q with %q", got.Text, got.Files)
	}
	if want := []Post{{Text: "The video", Files: []string{"a.mp4"}, Place: PlaceChannel}}; !reflect.DeepEqual(got.Posts, want) {
		t.Errorf("posts %+v, want %+v", got.Posts, want)
	}
	// A reply that says nothing after its last step is not empty.
	got, _ = collect(strings.NewReader(sse(`{"type":"text-delta","id":"t1","delta":"Stopping it."}`,
		`{"type":"tool-input-available","toolCallId":"c1","toolName":"stop","input":{}}`, `{"type":"finish"}`, "[DONE]")), Watch{})
	if got.Text != "Stopping it." {
		t.Errorf("answer %q", got.Text)
	}
}

// A reply that asks the person something carries the question; what the
// agent said before it is the answer, not a step.
func TestCollectKeepsTheQuestion(t *testing.T) {
	ask := func(id, end string) string {
		return sse(`{"type":"text-delta","id":"t1","delta":"Both are free."}`,
			`{"type":"tool-input-start","toolCallId":"`+id+`","toolName":"ask_person"}`,
			`{"type":"tool-input-available","toolCallId":"`+id+`","toolName":"ask_person","input":{"question":"Which time?",`+
				`"people":[{"name":"Alice","zone":"America/New_York"}],`+
				`"fields":[{"name":"slot","label":"Time","kind":"choice","options":[{"start":"2026-01-05T14:00:00Z","end":"2026-01-05T14:30:00Z"}]}]}}`,
			`{"type":"`+end+`","toolCallId":"`+id+`"}`, `{"type":"finish"}`, "[DONE]")
	}
	got, err := collect(strings.NewReader(ask("c1", "tool-output-available")), Watch{})
	if err != nil || got.Text != "Both are free." || got.Question == nil {
		t.Fatalf("%+v, %v", got, err)
	}
	q := got.Question
	if q.Question != "Which time?" || q.People[0].Zone != "America/New_York" || len(q.Fields) != 1 || q.Fields[0].Options[0].Start.IsZero() {
		t.Errorf("question %+v", q)
	}
	// One the tool refused was never asked.
	if got, _ = collect(strings.NewReader(ask("c1", "tool-output-error")), Watch{}); got.Question != nil {
		t.Errorf("a refused question is kept: %+v", got.Question)
	}
}

// An agent that hands a public question over says so in the answer.
func TestCollectTellsAQuestionHandedOver(t *testing.T) {
	got, err := collect(strings.NewReader(sse(
		`{"type":"tool-input-start","toolCallId":"c1","toolName":"answer_privately"}`,
		`{"type":"tool-input-available","toolCallId":"c1","toolName":"answer_privately","input":{"needs":"calendar"}}`,
		`{"type":"tool-output-available","toolCallId":"c1","output":{}}`, `{"type":"finish"}`, "[DONE]")), Watch{})
	if err != nil || !got.Private || got.Needs != "calendar" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

// An agent that says a message is not for it says so by its tool alone, which
// is no step to show; so when it is read later from the conversation.
func TestCollectTellsAMessageNotForTheAgent(t *testing.T) {
	var steps []Step
	got, err := collect(strings.NewReader(sse(
		`{"type":"reasoning-start","id":"r1"}`,
		`{"type":"tool-input-start","toolCallId":"c1","toolName":"not_for_me"}`,
		`{"type":"tool-input-available","toolCallId":"c1","toolName":"not_for_me","title":"Leaving it to Bob","input":{}}`,
		`{"type":"tool-output-available","toolCallId":"c1","output":{}}`, `{"type":"finish"}`, "[DONE]")), Watch{Step: func(s Step) { steps = append(steps, s) }})
	if err != nil || !got.NotForMe || !slices.Equal(steps, []Step{{}}) {
		t.Errorf("got %+v, %v, steps %+v", got, err, steps)
	}
	got, err = written([]chatbridge.Message{{Role: "assistant", Parts: []chatbridge.Part{
		{"type": "dynamic-tool", "toolCallId": "c1", "toolName": "not_for_me", "state": "output-available", "input": map[string]any{}},
	}}}, Watch{})
	if err != nil || !got.NotForMe {
		t.Errorf("read later: %+v, %v", got, err)
	}
	if got, _ = collect(strings.NewReader(sse(`{"type":"text-delta","delta":"not_for_me"}`, `{"type":"finish"}`, "[DONE]")), Watch{}); got.NotForMe {
		t.Error("its words count")
	}
}

// Each call of a connector's tool is told, by the connector and the tool;
// no other tool is.
func TestCollectTellsTheConnectorsUsed(t *testing.T) {
	var got []string
	_, err := collect(strings.NewReader(sse(
		`{"type":"tool-input-start","toolCallId":"c1","toolName":"mcp__tapas__gcalendar__list_events"}`,
		`{"type":"tool-input-available","toolCallId":"c1","toolName":"mcp__tapas__gcalendar__list_events","input":{}}`,
		`{"type":"tool-output-available","toolCallId":"c1","output":{}}`,
		`{"type":"tool-input-available","toolCallId":"c2","toolName":"mcp__tapas__list_workspaces","input":{}}`,
		`{"type":"tool-input-available","toolCallId":"c3","toolName":"mcp__other__gmail__send","input":{}}`,
		`{"type":"tool-input-available","toolCallId":"c4","toolName":"bash","input":{}}`, `{"type":"finish"}`, "[DONE]")),
		Watch{Uses: func(connector, tool string) { got = append(got, connector+" "+tool) }})
	if err != nil || !slices.Equal(got, []string{"gcalendar list_events"}) {
		t.Fatalf("got %q, %v", got, err)
	}
}
