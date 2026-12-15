package chat

import (
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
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
	got, err := collect(strings.NewReader(stream), func(id string) { seen = append(seen, id) })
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
	got, err := collect(strings.NewReader(sse(events...)), func(string) { announced++ })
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
	got, err := collect(strings.NewReader(sse(`{"type":"text-delta","id":"t1","delta":"Half"}`, `{"type":"error","errorText":"model unavailable"}`, `{"type":"finish"}`, "[DONE]")), nil)
	if err == nil || got.Text != "Half" || got.Error != "model unavailable" {
		t.Errorf("error chunk: %+v, %v", got, err)
	}
	got, err = collect(strings.NewReader(sse(`{"type":"text-delta","id":"t1","delta":"Half"}`)), nil)
	if !errors.Is(err, ErrReplyBroken) || got.Text != "Half" {
		t.Errorf("broken off: %+v, %v", got, err)
	}
}
