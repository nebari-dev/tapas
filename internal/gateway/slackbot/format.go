package slackbot

import (
	"strings"
	"unicode/utf8"
)

// maxAnswer is the most of an answer shown in Slack, in characters; a
// longer one is cut and links to the whole. Slack takes 12,000 characters
// of Markdown in a message.
const maxAnswer = 10_000

// maxPlain is the most of an answer in a post's plain text, which Slack
// shows in notifications and where it cannot show the Markdown.
const maxPlain = 3000

// message is what a reply shows: text in Slack's own markup and, for an
// answer, blocks, with text then only for notifications.
type message struct {
	text   string
	blocks []any
}

// answerMessage shows markdown, an answer as the agent wrote it, then
// notes and links, both in Slack's markup.
func answerMessage(markdown string, notes, links []string) message {
	plain, _ := cut(markdown, maxPlain)
	shown, whole := cut(markdown, maxAnswer)
	if !whole {
		notes = append(notes, "The answer is longer: open it to read the rest.")
	}
	blocks := []any{map[string]any{"type": "markdown", "text": shown}}
	for _, n := range append(notes, links...) {
		blocks = append(blocks, map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": n}}})
	}
	// Marks taken out can leave a group's name.
	text := quiet(escape(strings.NewReplacer("**", "", "`", "").Replace(plain)))
	return message{text: strings.Join(append([]string{text}, append(notes, links...)...), "\n\n"), blocks: blocks}
}

// cut is s to at most limit characters, ending at a line's end where one is
// near, with a code block it cuts through closed; whole when s fits.
func cut(s string, limit int) (out string, whole bool) {
	if utf8.RuneCountInString(s) <= limit {
		return s, true
	}
	out = string([]rune(s)[:limit])
	if i := strings.LastIndexByte(out, '\n'); i > len(out)/2 {
		out = out[:i]
	}
	fences := 0
	for line := range strings.Lines(out) {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			fences++
		}
	}
	if fences%2 == 1 {
		out += "\n```"
	}
	return out, false
}
