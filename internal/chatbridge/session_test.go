package chatbridge

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A session file pi saved, read back, is the conversation the chat shows
// for the same messages: one translation for both.
func TestSessionMessagesAreTheChatsHistoryOfTheSameMessages(t *testing.T) {
	var answer struct {
		Data struct {
			Messages []json.RawMessage `json:"messages"`
		} `json:"data"`
	}
	for _, l := range lines(t, "reopen.jsonl") {
		if bytes.Contains(l, []byte(`"command":"get_messages"`)) {
			if err := json.Unmarshal(l, &answer); err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if len(answer.Data.Messages) < 3 {
		t.Fatalf("the recording has %d messages", len(answer.Data.Messages))
	}
	var file strings.Builder
	file.WriteString(`{"type":"session","version":3,"id":"s-1","timestamp":"2026-12-14T07:01:57.000Z","cwd":"/home/user"}` + "\n")
	file.WriteString(`{"type":"model_change","id":"e0","provider":"javo","modelId":"m-1"}` + "\n")
	for i, m := range answer.Data.Messages {
		line, _ := json.Marshal(map[string]any{"type": "message", "id": i, "message": m})
		file.Write(append(line, '\n'))
	}
	file.WriteString(`{"type":"custom","id":"c1","customType":"javo-command","data":{}}` + "\n")
	file.WriteString("not json\n")

	got, err := SessionMessages(strings.NewReader(file.String()))
	if err != nil {
		t.Fatal(err)
	}
	if want := Messages(answer.Data.Messages); !reflect.DeepEqual(got, want) {
		t.Errorf("session messages:\n%+v\nwant the chat's history:\n%+v", got, want)
	}
}
