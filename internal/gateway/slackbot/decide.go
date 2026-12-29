package slackbot

import (
	"context"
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
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/plans"
)

// InteractionsRoute is where Slack delivers a press of a card's button.
const InteractionsRoute = "/slack/interactions"

// The buttons of a proposed change's card. A button's value is the plan's
// id.
const (
	ApproveAction = "plan_approve"
	DenyAction    = "plan_deny"
)

// Plans reads and decides the plans of the person in ctx, by the same
// checks as the browser; *apps.Workspaces is one.
type Plans interface {
	Plan(ctx context.Context, id string) (plans.Plan, error)
	DecidePlan(ctx context.Context, id string, approve bool, from string) (plans.Plan, error)
}

// cardActions are the changes a card can show whole, by what they change
// field by field. The others (a new app's files, a job's rules) are
// approved where all of it is shown.
var cardActions = []string{
	actions.Start, actions.Stop, actions.Restart, actions.Resize, actions.Delete,
	actions.AttachSecret, actions.DetachSecret, actions.ConnectorCall,
}

// maxSection is the most text Slack takes in a section block, in characters.
const maxSection = 3000

// changesText is pl's changes, a line each, for a plain text block: Slack
// reads no markup there, and a value's own lines are indented, so no value
// can pass for another field. whole is false when a card cannot show all of
// the change, which then is not approved in Slack.
func changesText(pl actions.Planned) (text string, whole bool) {
	var lines []string
	for _, c := range pl.Changes {
		line := c.Field + ": " + c.To
		if c.From != "" {
			line = c.Field + ": " + c.From + " → " + c.To
		}
		lines = append(lines, strings.ReplaceAll(line, "\n", "\n    "))
	}
	text = strings.Join(lines, "\n")
	whole = slices.Contains(cardActions, pl.Action) && pl.Job == nil && !hides(text) && !hides(pl.Summary)
	if utf8.RuneCountInString(text) > maxSection || utf8.RuneCountInString(pl.Summary) > maxSection/2 {
		text, _ = cut(text, maxSection-10)
		whole = false
	}
	return text, whole
}

// hides reports whether s has characters that do not show, or that change
// how those around them do (such as a right-to-left override). The joiner
// inside emoji is not one.
func hides(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool {
		return r != '\n' && r != '\t' && r != '\u200d' && (unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029')
	})
}

func plain(s string) map[string]any {
	return map[string]any{"type": "plain_text", "text": s, "emoji": false}
}

// planCard asks the person to decide p.
func (h *Handler) planCard(p plans.Plan) message {
	text, whole := changesText(p.Planned)
	title, _ := cut(p.Planned.Summary, maxSection/2)
	if n := p.Planned.TargetName; n != "" && !strings.Contains(title, n) {
		title += " (" + n + ")"
	}
	blocks := []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": "*Approve this change?*"}},
		map[string]any{"type": "section", "text": plain(title)}}
	if text != "" {
		blocks = append(blocks, map[string]any{"type": "section", "text": plain(text)})
	}
	review := link(h.approvalURL(p.ID), "See it in "+h.c.Product)
	var buttons []any
	if whole {
		approve := map[string]any{"type": "button", "text": plain("Approve"), "style": "primary", "action_id": ApproveAction, "value": p.ID}
		if p.Planned.Destructive {
			approve["style"] = "danger"
			approve["confirm"] = map[string]any{"title": plain("Are you sure?"), "text": plain("This may not be possible to undo."),
				"confirm": plain("Approve"), "deny": plain("Cancel"), "style": "danger"}
		}
		buttons = append(buttons, approve)
	} else {
		review = link(h.approvalURL(p.ID), "Review it in "+h.c.Product+" to approve it")
	}
	buttons = append(buttons, map[string]any{"type": "button", "text": plain("Deny"), "action_id": DenyAction, "value": p.ID})
	blocks = append(blocks, map[string]any{"type": "actions", "elements": buttons},
		map[string]any{"type": "context", "elements": []any{map[string]any{"type": "mrkdwn", "text": review}}})
	return message{text: escape(title) + ": " + link(h.approvalURL(p.ID), "review the change"), blocks: blocks}
}

func (h *Handler) approvalURL(plan string) string {
	return strings.TrimRight(h.c.PublicURL, "/") + "/approvals/" + url.PathEscape(plan)
}

// outcome is what a decided p's card says; "" while it is not settled.
func outcome(p plans.Plan) string {
	title, _ := cut(p.Planned.Summary, maxSection/2)
	switch p.State {
	case plans.Applied:
		return "Approved: " + escape(title)
	case plans.Rejected:
		return "Denied: " + escape(title)
	case plans.Failed:
		why, _ := cut(p.Error, maxSection/2)
		return "Approved, but it failed: " + escape(title+"\n"+why)
	}
	return ""
}

// propose posts the card of the plan id of the person in pctx in m's
// thread, and returns the card's ts. Where the plan cannot be read, it
// links to it.
func (h *Handler) propose(pctx context.Context, m Message, id string) string {
	if h.c.Plans != nil {
		p, err := h.c.Plans.Plan(pctx, id)
		if err == nil {
			return h.post(pctx, m, h.planCard(p))
		}
		slog.Warn("slack.plan_unread", "person", m.Person, "err", err)
	}
	h.reply(pctx, m, "A change waits for your approval: "+link(h.approvalURL(id), "Review the change"))
	return ""
}

// settle has the card ts of the plan id say what became of it, when it was
// decided.
func (h *Handler) settle(pctx context.Context, m Message, id, ts string) {
	if p, err := h.c.Plans.Plan(pctx, id); err == nil && outcome(p) != "" {
		h.update(pctx, m, ts, outcome(p))
	}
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
		TS       string `json:"ts"`
		ThreadTS string `json:"thread_ts"`
	} `json:"message"`
	Actions []struct {
		ActionID string `json:"action_id"`
		Value    string `json:"value"`
	} `json:"actions"`
}

// planIDPattern is a plan id, as package chat takes one from a reply.
var planIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// Interactions serves InteractionsRoute: a press of Approve or Deny on a
// card, checked as an event is (Slack's signature, the workspace), decides
// the plan as the person who pressed it, never as the one it was shown to.
// Only a person can press a button: an agent that posts in Slack as them
// cannot. Slack is answered at once.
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
	if json.Unmarshal([]byte(form.Get("payload")), &in) != nil || in.Type != "block_actions" || len(in.Actions) != 1 || h.c.Plans == nil {
		return
	}
	a := in.Actions[0]
	switch {
	case a.ActionID != ApproveAction && a.ActionID != DenyAction, !planIDPattern.MatchString(a.Value):
		return
	case in.Team.ID != h.c.TeamID, in.User.TeamID != "" && in.User.TeamID != h.c.TeamID:
		return
	case !userPattern.MatchString(in.User.ID), !channelPattern.MatchString(in.Channel.ID), in.Message.TS == "":
		return
	}
	m := Message{Channel: in.Channel.ID, ThreadTS: in.Message.ThreadTS}
	if m.ThreadTS == "" {
		m.ThreadTS = in.Message.TS
	}
	h.wg.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), h.c.WorkTimeout)
		defer cancel()
		h.decide(ctx, m, in.User.ID, a.Value, in.Message.TS, a.ActionID == ApproveAction)
	})
}

// decide decides the plan id as the person whose Slack account is user, and
// has the card ts say what became of it.
func (h *Handler) decide(ctx context.Context, m Message, user, id, ts string, approve bool) {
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
	if _, whole := changesText(p.Planned); approve && !whole {
		h.reply(ctx, m, link(h.approvalURL(id), "Review it in "+h.c.Product+" to approve it"))
		return
	}
	if p.State == plans.Pending && approve {
		title, _ := cut(p.Planned.Summary, maxSection/2)
		h.update(ctx, m, ts, "Approved, working on it: "+escape(title))
	}
	p, err = h.c.Plans.DecidePlan(pctx, id, approve, "slack")
	if now, rerr := h.c.Plans.Plan(context.WithoutCancel(pctx), id); rerr == nil {
		p = now
	}
	switch said := outcome(p); {
	case said != "":
		h.update(ctx, m, ts, said)
	case err != nil:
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
	return "Something went wrong. Try again in a minute."
}
