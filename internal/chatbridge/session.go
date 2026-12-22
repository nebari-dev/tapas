package chatbridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
)

// SessionMessages reads a session file pi saved (one JSON entry a line)
// into the conversation the chat shows: the message entries' messages, in
// the file's order, through Messages, as the chat's history is. Other
// entries (the header, model changes, custom entries) and lines that are
// not JSON are left out. A line longer than pi's lines may be is an error.
func SessionMessages(r io.Reader) ([]Message, error) {
	br := bufio.NewReaderSize(r, 64<<10)
	var raw []json.RawMessage
	for {
		line, err := readLine(br)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		var e struct {
			Type    string          `json:"type"`
			Message json.RawMessage `json:"message"`
		}
		if json.Unmarshal(line, &e) == nil && e.Type == "message" && len(e.Message) > 0 {
			raw = append(raw, e.Message)
		}
	}
	return Messages(raw), nil
}
