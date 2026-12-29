package chat

import (
	"encoding/json"
	"strings"
	"time"
)

// AskTool is the agent's tool to ask the person something with buttons,
// menus or a form (pod/files/agents/chat-ask.mjs). A call of it is the
// question; its answer is the person's next message.
const AskTool = "ask_person"

// The kinds of a question's field.
const (
	OneOf   = "choice"
	AnyOf   = "choices"
	Words   = "text"
	DayOnly = "date"
)

// Asked is a question the agent asks the person. The chat app is not
// trusted: whoever shows it bounds what it shows.
type Asked struct {
	Question string       `json:"question"`
	Fields   []AskedField `json:"fields"`
	// People are those besides the person that the options' times are for.
	People []struct {
		Name string `json:"name"`
		Zone string `json:"zone"`
	} `json:"people"`
}

// AskedField is one thing to fill in.
type AskedField struct {
	Name     string        `json:"name"`
	Label    string        `json:"label"`
	Kind     string        `json:"kind"`
	Options  []AskedOption `json:"options"`
	Optional bool          `json:"optional"`
	Long     bool          `json:"long"`
}

// AskedOption is a choice: a label, or a time from Start to End, which may
// be zero.
type AskedOption struct {
	Label, Detail string
	Start, End    time.Time
}

// asked is the question in a call's input, nil when it holds none.
func asked(input json.RawMessage) *Asked {
	var q Asked
	if json.Unmarshal(input, &q) != nil || strings.TrimSpace(q.Question) == "" || len(q.Fields) == 0 {
		return nil
	}
	return &q
}

// UnmarshalJSON reads an option as the agent wrote it: a time that is
// empty, or has no seconds, is no reason to lose the question.
func (o *AskedOption) UnmarshalJSON(b []byte) error {
	var in struct{ Label, Detail, Start, End string }
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*o = AskedOption{Label: in.Label, Detail: in.Detail, Start: instant(in.Start), End: instant(in.End)}
	return nil
}

func instant(s string) time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t
		}
	}
	return time.Time{}
}
