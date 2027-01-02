package slackbot

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
	"github.com/nebari-dev/javo/internal/reasons"
)

// InteractionsRoute is where Slack delivers a press of a card's button.
const InteractionsRoute = "/slack/interactions"

// The buttons of a proposed change's card. A button's value is the plan's
// id and a proof that the app made the button (stamp).
const (
	ApproveAction = "plan_approve"
	DenyAction    = "plan_deny"
)

// Plans reads and decides the plans of the person in ctx, by the same
// checks as the browser; *apps.Workspaces is one.
type Plans interface {
	Plan(ctx context.Context, id string) (plans.Plan, error)
	DecidePlan(ctx context.Context, id string, approve bool, from string) (plans.Plan, error)
	// PendingPlans are the ones that wait, by their stored ids.
	PendingPlans(ctx context.Context) ([]plans.Plan, error)
	// WithdrawPlan ends one the person wrote to the agent about instead of
	// deciding it; false when it no longer waited.
	WithdrawPlan(ctx context.Context, id string) (bool, error)
}

// cardActions are the changes a card can show whole, by what they change
// field by field; a job, by its settings and calls (job.go). The others (a
// new app's files) are approved where all of it is shown.
var cardActions = []string{
	actions.Start, actions.Stop, actions.Restart, actions.Resize, actions.Delete,
	actions.AttachSecret, actions.DetachSecret, actions.ConnectorCall, actions.JobConnectors,
}

// maxSection is the most text Slack takes in a section block, in characters.
const maxSection = 3000

// wordsOf is what a connector's call or a job does in the words of the agent
// that proposed it (actions.WordsParam), as they are; "" when it gave none.
// They are never a fact: a card marks them as the agent's.
func wordsOf(pl actions.Planned) string {
	if pl.Action != actions.ConnectorCall && pl.Job == nil {
		return ""
	}
	return strings.TrimSpace(unixLines(pl.Params[actions.WordsParam]))
}

// callTitle is the connector and the tool that the call pl reaches; "" when
// pl is not a call.
func callTitle(pl actions.Planned) string {
	slug, tool, ok := strings.Cut(pl.Target, "__")
	if pl.Action != actions.ConnectorCall || !ok {
		return ""
	}
	return callNames(nil).connector(actions.JobPlanCall{Connector: slug, ConnectorName: pl.TargetName, Account: pl.Account}) + ": " + tool
}

// titleOf is pl in a line or so, from what the platform knows and never from
// its agent's words.
func titleOf(pl actions.Planned) string {
	title, _ := cut(cmp.Or(callTitle(pl), jobTitle(pl), pl.Summary), maxSection/2)
	return title
}

// named is what a card says of pl without its buttons: head, and for a call
// what its agent said it does, marked as that. All of it is plain text.
func named(pl actions.Planned, head string) message {
	out := message{text: escape(head), blocks: []any{section(head)}}
	words := wordsOf(pl)
	if pl.Action != actions.ConnectorCall || words == "" || hides(words) || padded(words) {
		return out
	}
	label := "The agent's description:"
	shown, whole := cut(words, maxSection/4)
	if !whole {
		label = "The agent's description, shortened:"
	}
	out.blocks = append(out.blocks, footnote(plain(label)), richText("rich_text_quote", shown))
	return out
}

// changesText is what a card shows of pl, field by field (changeText): of a
// connector's call, every value it sends. why is a sentence on why the card
// does not show all of the change, which then is not approved in Slack; ""
// when it does.
func changesText(pl actions.Planned) (text runs, why string) {
	if pl.Job != nil || pl.Action == actions.JobConnectors {
		return jobText(pl)
	}
	words := wordsOf(pl)
	call := pl.Action == actions.ConnectorCall
	given := []string{titleOf(pl), pl.Summary, pl.TargetName, words}
	unclear := call && padded(words)
	for i, c := range pl.Changes {
		if i > 0 {
			text = append(text, run{text: "\n"})
		}
		text = append(text, changeText(c)...)
		field, to := unixLines(c.Field), unixLines(c.To)
		given = append(given, field, unixLines(c.From), to)
		// U+FFFD stands for what is sent but is no text.
		unclear = unclear || call && (padded(field) || padded(to) || strings.ContainsRune(field+to, utf8.RuneError))
	}
	switch {
	case !slices.Contains(cardActions, pl.Action):
		why = "This card cannot show all of the change."
	case utf8.RuneCountInString(text.String())+utf8.RuneCountInString(words) > maxSection, utf8.RuneCountInString(cmp.Or(callTitle(pl), pl.Summary)) > maxSection/2:
		why = "The change is too long for a card."
	case hides(text.String()), slices.ContainsFunc(given, hides), unclear, call && strings.ContainsAny(titleOf(pl), "\n\t"):
		why = "The change has characters or blank space that a card does not show."
	case slices.ContainsFunc(given, looksBold):
		why = "The change has letters that look like the card's own bold."
	}
	return text.fitting(), why
}

// fitting is s whole when a card takes it, else its start: the card then has
// no Approve and says why.
func fitting(s string) string {
	if utf8.RuneCountInString(s) > maxSection {
		s, _ = cut(s, maxSection-10)
	}
	return s
}

// run is a piece of a card's text. name is a name the card gives, which
// Slack shows in bold; a value never is.
type run struct {
	text string
	name bool
}

type runs []run

func (r runs) String() string {
	var b strings.Builder
	for _, x := range r {
		b.WriteString(x.text)
	}
	return b.String()
}

// fitting is as the function fitting, for r.
func (r runs) fitting() runs {
	if utf8.RuneCountInString(r.String()) <= maxSection {
		return r
	}
	var out runs
	left := maxSection - 10
	for _, x := range r {
		t := []rune(x.text)
		if len(t) >= left {
			return append(out, run{string(t[:left]), x.name})
		}
		out, left = append(out, x), left-len(t)
	}
	return out
}

// changeText is c on a line, or what it was and what it becomes on a line
// each under its field. A value's own further lines begin with a bar and
// names are in bold, so none can pass for another field or for a line the
// card writes, also where Slack wraps it.
func changeText(c actions.Change) runs {
	own := func(s string) string { return strings.ReplaceAll(unixLines(s), "\n", "\n    | ") }
	switch {
	case c.From == "" && c.To == "":
		return runs{{own(c.Field), true}}
	case c.From == "":
		return runs{{own(c.Field) + ":", true}, {text: " " + own(c.To)}}
	}
	return runs{{own(c.Field) + ":", true}, {text: "\n    "}, {"Before:", true}, {text: " " + own(c.From) + "\n    "}, {"After:", true}, {text: " " + own(c.To)}}
}

// unixLines is s, to be shown, with Windows line endings as the line breaks
// they are. What is sent keeps them.
func unixLines(s string) string { return strings.ReplaceAll(s, "\r\n", "\n") }

// looksBold reports whether s has mathematical letters, which look as if
// they were in the bold a card has for its names.
func looksBold(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return r >= 0x1d400 && r <= 0x1d7ff })
}

// lined is text as it is, in a block that keeps its lines: a section's
// plain text runs them together.
func lined(text string) map[string]any { return richText("rich_text_section", text) }

func richText(kind, text string) map[string]any { return styled(kind, runs{{text: text}}) }

// styled is text in a block of that kind, its names in bold.
func styled(kind string, text runs) map[string]any {
	elements := []any{}
	for _, x := range text {
		e := map[string]any{"type": "text", "text": x.text}
		if x.name {
			e["style"] = map[string]any{"bold": true}
		}
		if x.text != "" {
			elements = append(elements, e)
		}
	}
	return map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": kind, "elements": elements}}}
}

// unseen are the characters that show as nothing, or change how those around
// them do: Unicode's default ignorable ones, and blank letters and symbols
// (U+2800, U+FFFC, U+13441, U+13442, U+16FE4, U+1D159).
var unseen = []*unicode.RangeTable{
	unicode.Cf, unicode.Zl, unicode.Zp, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point,
	{
		R16: []unicode.Range16{{Lo: 0x2800, Hi: 0x2800, Stride: 1}, {Lo: 0xfffc, Hi: 0xfffc, Stride: 1}},
		R32: []unicode.Range32{{Lo: 0x13441, Hi: 0x13442, Stride: 1}, {Lo: 0x16fe4, Hi: 0x16fe4, Stride: 1}, {Lo: 0x1d159, Hi: 0x1d159, Stride: 1}},
	},
}

// hides reports whether s has characters that do not show, or that change
// how those around them do (such as a right-to-left override). What an emoji
// is made of is not that: one selector (U+FE0E, U+FE0F) after a symbol or in
// a keycap, and one joiner between two symbols. Marks on a letter hide each
// other when there are more than 4, and the Hebrew sin dot (U+05C2) shows on
// its own letter only.
func hides(s string) bool {
	rs := []rune(s)
	at := func(i int) rune {
		if i < 0 || i >= len(rs) {
			return 0
		}
		return rs[i]
	}
	symbol := func(r rune) bool {
		return r > unicode.MaxLatin1 && unicode.In(r, unicode.So, unicode.Sm, unicode.Sk) && !unicode.In(r, unseen...) ||
			strings.ContainsRune("\u00a9\u00ae\u203c\u2049\u3030", r)
	}
	marks := 0
	for i, r := range rs {
		prev, next := at(i-1), at(i+1)
		if marks++; !unicode.Is(unicode.M, r) {
			marks = 0
		}
		switch {
		case marks > 4, r == '\u05c2' && prev != '\u05e9' && prev != '\u05bc':
			return true
		case r == '\n', r == '\t':
		case (r == '\ufe0e' || r == '\ufe0f') && (symbol(prev) || next == '\u20e3' && strings.ContainsRune("0123456789#*", prev)):
		case r == '\u200d' && symbol(next) && (symbol(prev) || prev == '\ufe0f' && symbol(at(i-2))):
		case unicode.IsControl(r), unicode.In(r, unseen...):
			return true
		}
	}
	return false
}

// padded reports whether s has blank space that nobody would see is there,
// which could say something: more than two spaces, or a tab, at a line's end,
// more than two blank lines in a row, a run of more than 40 spaces or 10
// tabs, or that mixes them more than once, and a space other than U+0020, but
// for 16 no-break ones (U+00A0, U+202F), each between two characters. It is
// for what is posted for others, a job and a connector's call: another
// change to approve may hold any of it.
func padded(s string) bool {
	blank, unbroken := 0, 0
	for line := range strings.SplitSeq(s, "\n") {
		text := strings.TrimRight(line, " \t")
		end := line[len(text):]
		blank++
		if text != "" {
			blank = 0
		}
		if blank > 2 || len(end) > 2 || strings.Contains(end, "\t") {
			return true
		}
		rs := []rune(text)
		spaces, tabs, turns := 0, 0, 0
		for i, r := range rs {
			switch {
			case r == ' ' || r == '\t':
				if spaces+tabs > 0 && rs[i-1] != r {
					turns++
				}
				if r == ' ' {
					spaces++
				} else {
					tabs++
				}
				if spaces > 40 || tabs > 10 || turns > 1 {
					return true
				}
				continue
			case unicode.Is(unicode.Zs, r):
				unbroken++
				if r != '\u00a0' && r != '\u202f' || unbroken > 16 || i == 0 || i == len(rs)-1 || unicode.IsSpace(rs[i-1]) || unicode.IsSpace(rs[i+1]) {
					return true
				}
			}
			spaces, tabs, turns = 0, 0, 0
		}
	}
	return false
}

// askedBy says who asked for a change, as the gateway saw it.
func askedBy(by plans.Requester) string {
	name := func(shown, id string) string {
		if shown == "" || hides(shown) {
			return id
		}
		return shown
	}
	switch {
	case by.Person != "":
		return "Asked by " + name(by.PersonName, by.Person)
	case by.AppOwner != "":
		return "Asked by the app " + name(by.AppName, by.App) + ", made by " + name(by.AppOwnerName, by.AppOwner)
	case by.AppKind == "chat":
		return "Asked by your agent"
	case by.App != "":
		return "Asked by your app " + name(by.AppName, by.App)
	case by.Token != "":
		return "Asked with your API token " + by.Token
	case by.Job:
		return "Asked by one of your jobs"
	}
	return "Asked by you, signed in"
}

// effects is what a change does to people using the app, where its fields
// do not say, as the browser words it.
func effects(pl actions.Planned) string {
	var s string
	switch pl.Action {
	case actions.Stop:
		s = "The app goes offline. Its link does not work while it is stopped."
	case actions.Restart, actions.Resize, actions.AttachSecret, actions.DetachSecret:
		s = "The app is offline for a moment."
	case actions.Delete:
		s = "The app and its link are removed. Its home folder is kept."
	case actions.JobConnectors:
		s = jobEffects(pl.Job)
	}
	if pl.Destructive {
		s = strings.TrimSpace(s + " This cannot be undone.")
	}
	return s
}

// stamp is the value of the button action of the plan id in channel: the
// id, and a proof only the app can make, so a button someone else posts,
// such as an agent acting in Slack as the person, decides nothing whatever
// it is labelled. Not one copied from a card either: see Interactions.
func stamp(key []byte, action, channel, id string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("tapas-slack-button\x00" + action + "\x00" + channel + "\x00" + id))
	return id + "." + hex.EncodeToString(m.Sum(nil))
}

func plain(s string) map[string]any {
	return map[string]any{"type": "plain_text", "text": s, "emoji": false}
}

// section is text as it is, never folded behind "See more": what is
// approved is in view.
func section(text string) map[string]any {
	return map[string]any{"type": "section", "expand": true, "text": plain(text)}
}

// footnote is element in small print.
func footnote(element map[string]any) map[string]any {
	return map[string]any{"type": "context", "elements": []any{element}}
}

// shown are the blocks of p's card that say what is approved, and why some
// of it is not there (changesText).
func shown(p plans.Plan) (blocks []any, why string) {
	text, why := changesText(p.Planned)
	title := titleOf(p.Planned)
	if n := p.Planned.TargetName; n != "" && jobTitle(p.Planned) == "" && !strings.Contains(title, n) {
		title += " (" + n + ")"
	}
	blocks = []any{map[string]any{"type": "section", "text": mrkdwn("*Approve this change?*")}, section(title)}
	if w := fitting(wordsOf(p.Planned)); w != "" {
		blocks = append(blocks, footnote(plain("The agent's description, which nobody checked:")), richText("rich_text_quote", w))
	}
	if p.Planned.Action == actions.ConnectorCall {
		sent := "What is sent:"
		if len(text) == 0 {
			sent = "What is sent: only the call itself, with no values."
		}
		blocks = append(blocks, footnote(plain(sent)))
	}
	if len(text) > 0 {
		blocks = append(blocks, styled("rich_text_section", text))
	}
	if s := effects(p.Planned); s != "" {
		blocks = append(blocks, footnote(plain(s)))
	}
	return append(blocks, footnote(plain(askedBy(p.RequestedBy)))), why
}

// approval is what Approve on p's card carries: the plan's id and a digest of
// what the card shows, so a press approves that and nothing else.
func approval(p plans.Plan) string {
	blocks, _ := shown(p)
	raw, _ := json.Marshal(blocks) // strings and maps of them: cannot fail
	sum := sha256.Sum256(raw)
	return p.ID + "." + hex.EncodeToString(sum[:])
}

// planCard asks the person whose direct messages are channel to decide p,
// with buttons stamped with key.
func (h *Handler) planCard(p plans.Plan, channel string, key []byte) message {
	blocks, why := shown(p)
	title := titleOf(p.Planned)
	var buttons []any
	if why == "" {
		approve := map[string]any{"type": "button", "text": plain("Approve"), "style": "primary", "action_id": ApproveAction,
			"value": stamp(key, ApproveAction, channel, approval(p))}
		if p.Planned.Destructive {
			approve["style"] = "danger"
			approve["confirm"] = map[string]any{"title": plain("Are you sure?"), "text": plain("This may not be possible to undo."),
				"confirm": plain("Approve"), "deny": plain("Cancel"), "style": "danger"}
		}
		buttons = append(buttons, approve)
	}
	buttons = append(buttons, map[string]any{"type": "button", "text": plain("Deny"), "action_id": DenyAction,
		"value": stamp(key, DenyAction, channel, p.ID)})
	blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons})
	switch {
	case why != "":
		blocks = append(blocks, footnote(mrkdwn(escape(why)+" "+link(h.approvalURL(p.ID), "Review it in "+h.c.Product+" to approve it"))))
	case p.Planned.Job != nil:
		blocks = append(blocks, footnote(mrkdwn(link(h.approvalURL(p.ID), "See each call and rule in full"))))
	case p.Planned.Action == actions.ConnectorCall:
		blocks = append(blocks, footnote(mrkdwn(link(h.approvalURL(p.ID), "See it in "+h.c.Product))))
	}
	return message{text: escape(title) + ": " + link(h.approvalURL(p.ID), "review the change"), blocks: blocks}
}

func (h *Handler) approvalURL(plan string) string {
	return strings.TrimRight(h.c.PublicURL, "/") + "/approvals/" + url.PathEscape(plan)
}

// outcome is what a decided p's card says; false while it is not settled.
func outcome(p plans.Plan) (message, bool) {
	title := titleOf(p.Planned)
	switch p.State {
	case plans.Applied:
		return named(p.Planned, "Approved: "+title), true
	case plans.Rejected:
		return named(p.Planned, "Denied: "+title), true
	case plans.Failed:
		if p.Error == reasons.Msg(reasons.MsgPlanAnsweredInstead) || p.Error == reasons.Msg(reasons.MsgConnectorCallWithdrawn) {
			return named(p.Planned, "Not done: "+title), true
		}
		why, _ := cut(p.Error, maxSection/3)
		return named(p.Planned, "Approved, but it failed: "+title+"\n"+why), true
	}
	return message{}, false
}

// waits names the plan id, for where its card cannot be shown.
func (h *Handler) waits(id string) string {
	return "A change waits for your approval: " + link(h.approvalURL(id), "Review the change")
}

// propose posts the card of the plan id of the person in pctx in m's
// thread, and returns its ts, "" when it could not. Where the plan cannot
// be read, it links to it.
func (h *Handler) propose(pctx context.Context, m Message, id string) string {
	keys, err := h.keys.load()
	if err != nil || h.c.Plans == nil {
		return h.reply(pctx, m, h.waits(id))
	}
	p, err := h.c.Plans.Plan(pctx, id)
	if err != nil {
		slog.Warn("slack.plan_unread", "person", m.Person, "err", err)
		return h.reply(pctx, m, h.waits(id))
	}
	return h.post(pctx, m, h.planCard(p, m.Channel, keys.signing))
}

// proposeRest posts the cards of the changes the chat proposed since the
// work on m began that no thread has a card of: one asked for with a
// command, not a tool, is not in the reply (chat.Answer.Plans). Of two
// answers made at once, the first to end shows it.
func (h *Handler) proposeRest(pctx context.Context, m Message) {
	if h.c.Plans == nil {
		return
	}
	pending, err := h.c.Plans.PendingPlans(pctx)
	if err != nil {
		slog.Warn("slack.plans_unread", "person", m.Person, "err", err)
		return
	}
	for _, p := range pending {
		if p.RequestedBy.AppKind != chat.Kind || p.CreatedAt.Before(m.at.Started) ||
			slices.ContainsFunc(m.at.Cards, func(c card) bool { return c.Plan == p.ID || plans.StoredID(c.Plan) == p.ID }) {
			continue
		}
		if !h.first(pctx, m, p.ID) {
			continue
		}
		m.at.Cards = append(m.at.Cards, card{p.ID, h.propose(pctx, m, p.ID)})
		h.keep(pctx, m)
	}
}

// first reports whether m's answer is the one to show the card of the plan
// with the stored id plan: no other has, on any gateway. When that cannot be
// told it is: a second card does less harm than none.
func (h *Handler) first(ctx context.Context, m Message, plan string) bool {
	ok, err := h.c.DB.SlackEvents().Card(ctx, plan, m.event, h.c.Now())
	if err != nil {
		slog.Error("slack.event_record", "err", err)
		return true
	}
	return ok
}

// settle has the card ts of the plan id say what became of it, and reports
// whether it was decided.
func (h *Handler) settle(pctx context.Context, m Message, id, ts string) bool {
	if h.c.Plans == nil {
		return false
	}
	p, err := h.c.Plans.Plan(pctx, id)
	if err != nil {
		return false
	}
	said, settled := outcome(p)
	if settled {
		h.update(pctx, m, ts, said)
	}
	return settled
}

// interaction is the part of a button press read.
type interaction struct {
	Type string `json:"type"`
	Team struct {
		ID string `json:"id"`
	} `json:"team"`
	User struct {
		ID     string `json:"id"`
		TeamID string `json:"team_id"`
	} `json:"user"`
	Channel struct {
		ID string `json:"id"`
	} `json:"channel"`
	Message struct {
		User     string `json:"user"`
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
	// State is what a form's fields hold, by block and action.
	State struct {
		Values map[string]map[string]filled `json:"values"`
	} `json:"state"`
}

// planIDPattern is a plan id, as package chat takes one from a reply.
var planIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Interactions serves InteractionsRoute: a press on a question the agent
// asked (question.go), on one a workflow asked (workflow.go), on what may be
// posted in a channel (post.go, public.go), or of Approve
// or Deny on a card, checked as an event is (Slack's signature, the
// workspace), is taken as the person who pressed it, never as the one it
// was shown to.
// The card must be the app's own: its button carries the app's stamp for
// this channel, and the message is not the person's, whose agent may post
// as them and could copy a button (only they and the app write in their
// direct messages with it). Slack is answered at once.
func (h *Handler) Interactions(w http.ResponseWriter, r *http.Request) {
	body, ok := h.verified(w, r)
	if !ok {
		return
	}
	w.WriteHeader(http.StatusOK)
	form, err := url.ParseQuery(string(body))
	if err != nil {
		return
	}
	var in interaction
	if json.Unmarshal([]byte(form.Get("payload")), &in) != nil || in.Type != "block_actions" || len(in.Actions) != 1 {
		return
	}
	a := in.Actions[0]
	question := a.ActionID == SendAction || strings.HasPrefix(a.ActionID, PickAction)
	workflow := a.ActionID == WorkflowSend || strings.HasPrefix(a.ActionID, WorkflowPick)
	id, _, _ := strings.Cut(a.Value, ".")
	toChannel := a.ActionID == ShareAction || a.ActionID == ShareChannelAction
	proposed := a.ActionID == PostAction || a.ActionID == CancelAction
	switch {
	case proposed:
		if !planIDPattern.MatchString(id) {
			return
		}
	case toChannel:
		if !sharePattern.MatchString(id) {
			return
		}
	case workflow:
		if h.c.Questions == nil || !planIDPattern.MatchString(id) {
			return
		}
	case !question && (h.c.Plans == nil || a.ActionID != ApproveAction && a.ActionID != DenyAction || !planIDPattern.MatchString(id)):
		return
	}
	switch {
	case in.Team.ID != h.c.TeamID, in.User.TeamID != "" && in.User.TeamID != h.c.TeamID:
		return
	case !userPattern.MatchString(in.User.ID), !channelPattern.MatchString(in.Channel.ID), in.Message.TS == "":
		return
	case in.Message.User == "", in.Message.User == in.User.ID:
		slog.Warn("slack.button_refused", "channel", in.Channel.ID, "reason", "not a message of the app's")
		return
	}
	m := Message{Channel: in.Channel.ID, ThreadTS: in.Message.ThreadTS}
	if m.ThreadTS == "" {
		m.ThreadTS = in.Message.TS
	}
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	activity := link(strings.TrimRight(h.c.PublicURL, "/")+"/activity", "See what waits on you")
	h.wg.Go("act on a press", func() {
		ctx, cancel := context.WithTimeout(context.Background(), h.c.WorkTimeout)
		defer cancel()
		if question {
			h.answered(ctx, keys.signing, m, in.User.ID, in.Message.TS, a.ActionID, a.Value, in.State.Values)
			return
		}
		// What the app stamped: the id, and on Approve what its card showed
		// (approval). A card from before the signing secret changed has another
		// stamp.
		stamped := id
		if i := strings.LastIndexByte(a.Value, '.'); a.ActionID == ApproveAction && i > 0 {
			stamped = a.Value[:i]
		}
		if !hmac.Equal([]byte(a.Value), []byte(stamp(keys.signing, a.ActionID, m.Channel, stamped))) {
			slog.Warn("slack.button_refused", "channel", m.Channel, "reason", "stamp")
			h.reply(ctx, m, "That button does not work any more. "+activity)
			return
		}
		if toChannel {
			h.shareAnswer(ctx, m, in.User.ID, id, in.Message.TS, a.ActionID == ShareChannelAction)
			return
		}
		if proposed {
			h.decidePost(ctx, m, in.User.ID, id, in.Message.TS, a.ActionID == PostAction)
			return
		}
		if workflow {
			h.answerWorkflow(ctx, m, in.User.ID, id, in.Message.TS, a.ActionID, in.State.Values)
			return
		}
		approved := ""
		if a.ActionID == ApproveAction {
			approved = stamped
		}
		h.decide(ctx, m, in.User.ID, id, in.Message.TS, approved)
	}, func() {
		ctx, cancel := context.WithTimeout(context.Background(), replyTimeout)
		defer cancel()
		h.reply(ctx, m, "Something went wrong on our side, but it may have been done all the same. Check before you ask for it again. "+activity)
	})
}

// decide decides the plan id as the person whose Slack account is user, and
// has the card ts say what became of it; it keeps its buttons while the
// plan still waits. approved is what they approve (approval), "" to deny.
func (h *Handler) decide(ctx context.Context, m Message, user, id, ts, approved string) {
	approve := approved != ""
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return
	}
	m.Person = person
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return
	}
	p, err := h.c.Plans.Plan(pctx, id)
	if err != nil {
		h.reply(ctx, m, escape(why(err)))
		return
	}
	// The button is not there for these; a press is not taken at its word.
	if _, why := changesText(p.Planned); approve && why != "" {
		h.reply(ctx, m, link(h.approvalURL(id), "Review it in "+h.c.Product+" to approve it"))
		return
	}
	// The card showed something else, as one of an earlier version did.
	if p.State == plans.Pending && approve && approved != approval(p) {
		if keys, err := h.keys.load(); err == nil {
			h.update(ctx, m, ts, h.planCard(p, m.Channel, keys.signing))
		}
		h.reply(ctx, m, "Nothing was approved: the card did not show the change as it does now. Read it again, then press Approve.")
		return
	}
	if p.State == plans.Pending && approve {
		h.update(ctx, m, ts, named(p.Planned, "Approved, working on it: "+titleOf(p.Planned)))
	}
	_, err = h.c.Plans.DecidePlan(pctx, id, approve, "slack")
	if now, rerr := h.c.Plans.Plan(context.WithoutCancel(pctx), id); rerr == nil {
		p = now
	}
	switch said, settled := outcome(p); {
	case settled:
		h.update(ctx, m, ts, said)
	case err != nil:
		if keys, kerr := h.keys.load(); kerr == nil && p.State == plans.Pending {
			h.update(ctx, m, ts, h.planCard(p, m.Channel, keys.signing))
		}
		h.reply(ctx, m, escape(why(err)))
	}
}

// why is err for the person: the catalog's reason, never an internal error.
func why(err error) string {
	var d *problem.Details
	if errors.As(err, &d) {
		return d.Error()
	}
	slog.Error("slack.plan", "err", err)
	return wentWrong
}
