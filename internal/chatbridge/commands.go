package chatbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// RouteCommands lists the slash commands pi has: its prompt templates,
// skills and extension commands.
const RouteCommands = "GET /v1/commands"

// ReservedPrefixes start the names of the commands the bridge sends pi
// itself (ConnectorsCommand, RecordCommand, SkillsCommand). They are never
// listed, and a message that names one is refused.
var ReservedPrefixes = []string{"javo-", "tapas-"}

// IsReserved reports whether name, a command's name, is kept for the
// bridge (ReservedPrefixes).
func IsReserved(name string) bool {
	return slices.ContainsFunc(ReservedPrefixes, func(p string) bool { return strings.HasPrefix(name, p) })
}

// RecordCommand is the pi command that keeps a command typed in the chat
// in the saved conversation, as a custom entry of type RecordEntry, so the
// conversation opened again shows it as it was typed. Its argument is a
// Record as JSON. pod/files/agents/chat-commands.mjs registers it.
const RecordCommand = "javo-command-record"

// RecordEntry is the type of the custom entries RecordCommand appends.
const RecordEntry = "javo-command"

// The commands the bridge runs itself: pi has them only in its terminal.
const (
	// CompactCommand compacts the conversation, with optional instructions.
	CompactCommand = "compact"
	// NameCommand names the conversation: the title the list shows.
	NameCommand = "name"
)

// MaxTitle is the longest title NameCommand takes, in characters.
const MaxTitle = 200

// compactWait bounds a compaction: one request to the model that
// summarizes the conversation.
const compactWait = 10 * time.Minute

// typedWithin is how soon after a prompt command was sent pi must have
// stamped the message it saved for it, in milliseconds: one that did not
// start a run leaves a record no message stands for.
const typedWithin = 60_000

// commandsFresh is how long a list of pi's commands is kept.
const commandsFresh = 30 * time.Second

// SlashCommand is a slash command pi has, as RouteCommands lists it.
type SlashCommand struct {
	// Name is what follows the slash; a skill's starts with "skill:".
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	// Source is "prompt" (a prompt template), "skill" or "extension".
	Source string `json:"source"`
	// Path is a skill's folder as a path in the home, empty for a skill
	// outside it and for every other command.
	Path string `json:"path,omitempty"`
}

// SlashCommandList is the answer of RouteCommands.
type SlashCommandList struct {
	Items []SlashCommand `json:"items"`
}

// Record is a command kept in the saved conversation (RecordCommand).
type Record struct {
	// Text is the message as the person typed it.
	Text string `json:"text"`
	// Note says what ran, for a command that has no reply.
	Note string `json:"note,omitempty"`
	// Typed marks a prompt template or skill: pi saved its expanded text as
	// the person's message, which Text then stands in for.
	Typed bool `json:"typed,omitempty"`
	// At is when it ran, in milliseconds since the epoch, on the clock pi
	// stamps its messages with.
	At int64 `json:"at"`
}

// NotePart is the type of the part, and of the stream chunk, that says
// what a command with no reply did: {"type": NotePart, "data": {"note": ...}}.
const NotePart = "data-command"

func noteChunk(note string) Chunk {
	return Chunk{"type": NotePart, "data": map[string]any{"note": note}}
}

// slashCommand splits a message that starts with a slash into the
// command's name and its arguments. False for any other message, and for a
// slash alone.
func slashCommand(text string) (name, args string, ok bool) {
	rest, ok := strings.CutPrefix(text, "/")
	if !ok {
		return "", "", false
	}
	name, args, _ = strings.Cut(rest, " ")
	if i := strings.IndexAny(name, "\n\t"); i >= 0 {
		name, args = name[:i], rest[i+1:]
	}
	return name, strings.TrimSpace(args), name != ""
}

// CommandName is the name of the command a message starts with, "" for a
// message that is not a command.
func CommandName(text string) string {
	name, _, _ := slashCommand(text)
	return name
}

// Reserved reports whether a message names one of the bridge's own
// commands (ReservedPrefixes).
func Reserved(text string) bool {
	name, _, ok := slashCommand(text)
	return ok && IsReserved(name)
}

// Title is the title a /name message gives, and whether it gives one: its
// first line, of at most MaxTitle characters. ok is false for any message
// that is not /name.
func Title(text string) (title string, isName bool, ok bool) {
	name, args, cmd := slashCommand(text)
	if !cmd || name != NameCommand {
		return "", false, false
	}
	title, _, _ = strings.Cut(args, "\n")
	title = strings.TrimSpace(title)
	return title, true, title != "" && utf8.RuneCountInString(title) <= MaxTitle
}

// piCommands is pi's get_commands answer, without the bridge's own commands
// and pi's built-in extensions (sourceInfo.source "builtin": /mcp and
// /llama, which manage pi itself and need its terminal).
func piCommands(ctx context.Context, p *pi, home string) ([]SlashCommand, error) {
	resp, err := p.request(ctx, map[string]any{"type": "get_commands"})
	if err != nil {
		return nil, err
	}
	var data struct {
		Commands []struct {
			Name        string `json:"name"`
			Description string `json:"description"`
			Source      string `json:"source"`
			SourceInfo  struct {
				Source string `json:"source"`
				Path   string `json:"path"`
			} `json:"sourceInfo"`
		} `json:"commands"`
	}
	if !resp.Success || json.Unmarshal(resp.Data, &data) != nil {
		return nil, errors.New("pi did not list its commands")
	}
	out := []SlashCommand{}
	for _, c := range data.Commands {
		if c.Name == "" || IsReserved(c.Name) || c.SourceInfo.Source == "builtin" {
			continue
		}
		if !slices.Contains([]string{"prompt", "skill", "extension"}, c.Source) {
			continue
		}
		sc := SlashCommand{Name: c.Name, Description: c.Description, Source: c.Source}
		if c.Source == "skill" {
			sc.Path = homeFolder(home, c.SourceInfo.Path)
		}
		out = append(out, sc)
	}
	return out, nil
}

// homeFolder is the folder of file, as a path in home; empty when it is not
// inside home.
func homeFolder(home, file string) string {
	if home == "" || !filepath.IsAbs(file) {
		return ""
	}
	rel, err := filepath.Rel(home, filepath.Dir(file))
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return ""
	}
	return filepath.ToSlash(rel)
}

// has reports whether pi lists the command name, of the bridge's own too,
// and from which source ("" when it does not).
func has(ctx context.Context, p *pi, name string) string {
	resp, err := p.request(ctx, map[string]any{"type": "get_commands"})
	if err != nil || !resp.Success {
		return ""
	}
	var data struct {
		Commands []struct {
			Name   string `json:"name"`
			Source string `json:"source"`
		} `json:"commands"`
	}
	if json.Unmarshal(resp.Data, &data) != nil {
		return ""
	}
	for _, c := range data.Commands {
		if c.Name == name {
			return c.Source
		}
	}
	return ""
}

// commands answers the commands pi has. Every pi of the bridge has the same
// ones (the extensions it is started with, the person's prompts and skills),
// so a running pi is asked; with none running, a pi is started for a new
// conversation id and stopped again. Pi saves no session before a reply, so
// that leaves nothing behind. The answer is kept for commandsFresh.
func (b *Bridge) commands(w http.ResponseWriter, r *http.Request) {
	b.mu.Lock()
	if b.listed != nil && b.cfg.Now().Sub(b.listedAt) < commandsFresh {
		items := b.listed
		b.mu.Unlock()
		writeJSON(w, http.StatusOK, SlashCommandList{Items: items})
		return
	}
	var held *conv
	for _, c := range b.convs {
		if c.pi.running() && !c.public {
			held = c
			c.refs++
			break
		}
	}
	b.mu.Unlock()
	scratch := ""
	if held == nil {
		scratch = newUUID()
		c, err := b.acquire(r.Context(), scratch, true)
		switch {
		case errors.Is(err, errTooMany):
			writeError(w, http.StatusTooManyRequests, CodeTooMany, "Too many conversations are replying at once. Wait for one to finish, then try again.")
			return
		case err != nil:
			b.cfg.Log.Warn("pi did not start", "error", err)
			writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not start.")
			return
		}
		held = c
	}
	ctx, cancel := context.WithTimeout(r.Context(), b.cfg.Wait)
	items, err := piCommands(ctx, held.pi, b.cfg.Home)
	cancel()
	b.mu.Lock()
	held.refs--
	if scratch != "" && b.convs[scratch] == held && held.refs == 0 {
		b.stopLocked(scratch)
	}
	if err == nil {
		b.listed, b.listedAt = items, b.cfg.Now()
	}
	b.mu.Unlock()
	if err != nil {
		writeError(w, http.StatusBadGateway, CodePiFailed, "The chat did not list its commands.")
		return
	}
	writeJSON(w, http.StatusOK, SlashCommandList{Items: items})
}

// newUUID is a random UUID (version 4) in lower case.
func newUUID() string {
	h := newID() + newID()
	b := []byte(h)
	b[12] = '4'
	b[16] = "89ab"[b[16]%4]
	s := string(b)
	return s[:8] + "-" + s[8:12] + "-" + s[12:16] + "-" + s[16:20] + "-" + s[20:]
}

// record keeps rec in conversation c's saved session (RecordCommand), when
// pi has the extension that does. A pi without it keeps nothing: the
// command still ran.
func (b *Bridge) record(ctx context.Context, c *conv, rec Record) {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
	defer cancel()
	if has(ctx, c.pi, RecordCommand) != "extension" {
		return
	}
	j, err := json.Marshal(rec)
	if err != nil {
		return
	}
	resp, err := c.pi.request(ctx, map[string]any{"type": "prompt", "message": "/" + RecordCommand + " " + string(j)})
	if err != nil || !resp.Success {
		b.cfg.Log.Warn("pi did not keep a command", "error", err)
	}
}

// builtin runs one of the bridge's own commands (CompactCommand,
// NameCommand) as the run of conversation c: its stream is a start, the
// note of what ran, and a finish, or an error. The command is kept in the
// saved conversation.
func (b *Bridge) builtin(c *conv, run *run, text string, do func(ctx context.Context) (string, error)) {
	defer b.finish(c, run)
	run.add(Chunk{"type": "start", "messageId": newID()})
	ctx := context.Background()
	note, err := do(ctx)
	if err != nil {
		run.add(Chunk{"type": "error", "errorText": err.Error()}, Chunk{"type": "finish", "finishReason": "error"})
		return
	}
	b.record(ctx, c, Record{Text: text, Note: note, At: b.cfg.Now().UnixMilli()})
	run.add(noteChunk(note), Chunk{"type": "finish", "finishReason": "stop"})
}

// nothingToCompact is what the chat says for each of pi's refusals that
// mean there is nothing to do (pi 1.4.0, core/agent-session.js, compact).
var nothingToCompact = map[string]string{
	"Nothing to compact (session too small)": "This chat is still short, so there is nothing to compact yet.",
	"Already compacted":                      "This chat is already compacted.",
}

// compact compacts conversation c, with instructions when not empty.
func (b *Bridge) compact(c *conv, instructions string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, compactWait)
		defer cancel()
		cmd := map[string]any{"type": "compact"}
		if instructions != "" {
			cmd["customInstructions"] = instructions
		}
		resp, err := c.pi.request(ctx, cmd)
		if err != nil {
			return "", errors.New("The chat did not compact the conversation.")
		}
		if note := nothingToCompact[resp.Error]; !resp.Success && note != "" {
			return note, nil
		}
		if !resp.Success {
			return "", fmt.Errorf("The chat did not compact the conversation: %s", resp.Error)
		}
		var d struct {
			TokensBefore         int `json:"tokensBefore"`
			EstimatedTokensAfter int `json:"estimatedTokensAfter"`
		}
		if json.Unmarshal(resp.Data, &d) == nil && d.TokensBefore > 0 && d.EstimatedTokensAfter > 0 {
			return fmt.Sprintf("Compacted the conversation from about %s tokens to about %s.", thousands(d.TokensBefore), thousands(d.EstimatedTokensAfter)), nil
		}
		return "Compacted the conversation.", nil
	}
}

// rename names conversation c.
func (b *Bridge) rename(c *conv, title string) func(context.Context) (string, error) {
	return func(ctx context.Context) (string, error) {
		ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
		defer cancel()
		resp, err := c.pi.request(ctx, map[string]any{"type": "set_session_name", "name": title})
		if err != nil || !resp.Success {
			return "", errors.New("The chat did not rename the conversation.")
		}
		return "Renamed this conversation “" + title + "”.", nil
	}
}

// thousands writes n with commas between groups of three digits.
func thousands(n int) string {
	s := fmt.Sprint(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// records reads the commands kept in a session file (RecordEntry), in the
// order they ran.
func records(path string) []Record {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	mark := []byte(`"` + RecordEntry + `"`)
	var out []Record
	for {
		line, err := readLine(r)
		if err != nil {
			break
		}
		if !bytes.Contains(line, mark) {
			continue
		}
		var e struct {
			Type       string `json:"type"`
			CustomType string `json:"customType"`
			Data       Record `json:"data"`
		}
		if json.Unmarshal(line, &e) != nil || e.Type != "custom" || e.CustomType != RecordEntry || !strings.HasPrefix(e.Data.Text, "/") {
			continue
		}
		out = append(out, e.Data)
	}
	slices.SortStableFunc(out, func(a, b Record) int { return int(a.At - b.At) })
	return out
}

// withRecords puts the commands kept in a conversation back in its
// messages. A prompt template or skill (Typed) is shown as typed in place of
// the text pi expanded it to: the first message of the person's from when it
// ran. Any other command is the person's message as typed and a reply with
// its note, before the first message that came after it.
func withRecords(msgs []Message, recs []Record) []Message {
	if len(recs) == 0 {
		return msgs
	}
	out := slices.Clone(msgs)
	used := map[int]bool{}
	for _, r := range recs {
		if r.Typed {
			for i, m := range out {
				if m.Role == "user" && !used[i] && m.At >= r.At && m.At-r.At < typedWithin {
					used[i] = true
					parts := []Part{{"type": "text", "text": r.Text}}
					for _, p := range m.Parts {
						if p["type"] != "text" {
							parts = append(parts, p)
						}
					}
					out[i].Parts = parts
					break
				}
			}
			continue
		}
		at := len(out)
		for i, m := range out {
			if m.At > r.At {
				at = i
				break
			}
		}
		id := fmt.Sprintf("c%d", r.At)
		pair := []Message{
			{ID: id, Role: "user", Parts: []Part{{"type": "text", "text": r.Text}}, At: r.At},
			{ID: id + "-note", Role: "assistant", Parts: []Part{{"type": NotePart, "data": map[string]any{"note": r.Note}}}, At: r.At},
		}
		out = slices.Insert(out, at, pair...)
		// Indexes of messages marked used move with the insert.
		moved := map[int]bool{}
		for i := range used {
			if i >= at {
				moved[i+2] = true
			} else {
				moved[i] = true
			}
		}
		used = moved
	}
	return out
}

// terminalOnly are pi's built-in commands that exist only in its terminal
// (pi 1.4.0, core/slash-commands.js, BUILTIN_SLASH_COMMANDS): in RPC mode
// pi sends them to the model as words. The bridge runs /compact and /name
// itself, and the chat runs /new and /model in the browser.
var terminalOnly = map[string]bool{
	"settings": true, "model": true, "tree": true, "thinking": true, "scoped-models": true, "export": true,
	"import": true, "share": true, "bug": true, "copy": true, "session": true, "changelog": true,
	"hotkeys": true, "fork": true, "clone": true, "trust": true, "login": true, "logout": true,
	"new": true, "resume": true, "reload": true, "quit": true,
}

// terminalOnlyNote is what the chat says for one of pi's terminal-only
// commands, "" for any other name.
func terminalOnlyNote(name string) string {
	if !terminalOnly[name] {
		return ""
	}
	return "/" + name + " works only in pi's own terminal, not in the chat: open a pi app from Apps to run it there."
}

// commandNote is what the chat says a command with no reply did: what it
// told the person (its notices), and, when it asked a question the chat
// cannot show (a dialog, answered as cancelled), where to run it instead.
// "Ran /name." when it said nothing.
func commandNote(text, name string, events [][]byte) string {
	var said []string
	asked := false
	for _, ev := range events {
		var e struct {
			Type    string `json:"type"`
			Method  string `json:"method"`
			Message string `json:"message"`
		}
		if json.Unmarshal(ev, &e) != nil || e.Type != "extension_ui_request" {
			continue
		}
		switch {
		case e.Method == "notify" && strings.TrimSpace(e.Message) != "":
			said = append(said, strings.TrimSpace(e.Message))
		case dialogs[e.Method]:
			asked = true
		}
	}
	if asked {
		said = append(said, strings.TrimSpace(text)+" waits for an answer typed in pi's own terminal, which the chat cannot give: run it in a pi app from Apps instead.")
	}
	if len(said) == 0 {
		return "Ran /" + name + "."
	}
	return strings.Join(said, "\n")
}
