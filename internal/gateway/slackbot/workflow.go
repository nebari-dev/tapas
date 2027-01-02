package slackbot

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/deliver"
	"github.com/nebari-dev/javo/internal/gateway/workflowrun"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// The buttons of a question a workflow asks: WorkflowPick and a choice's
// number, and WorkflowSend for an answer in words. A button's value is the
// question's id with the app's stamp; what a choice says is read from the
// question, never from the button.
const (
	WorkflowPick = "flow_pick_"
	WorkflowSend = "flow_send"
)

// workflowField is the block and action id of the field for an answer in
// words.
const workflowField = "flow_answer"

// Questions are what workflows ask the person in ctx, read and answered by
// the same checks as in the browser; *workflowrun.API is one.
type Questions interface {
	Question(ctx context.Context, id string) (workflowrun.PersonQuestion, error)
	Answer(ctx context.Context, id, answer, from string) error
}

// How the cards are kept up to date: a pass every questionsEvery takes at
// most questionsAtOnce of each kind.
const (
	questionsEvery  = 5 * time.Second
	questionsAtOnce = 20
)

func (h *Handler) showQuestions(ctx context.Context) {
	if h.c.Questions == nil {
		return
	}
	t := time.NewTicker(questionsEvery)
	defer t.Stop()
	for {
		guarded("show questions", func() { h.ShowQuestions(ctx) }, nil)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// ShowQuestions has the cards of questions that ended, wherever and however,
// say so, and sends the notices that wait for people who connected their
// Slack account (internal/deliver) to their direct messages with the app:
// an open question a workflow asks them as its card.
func (h *Handler) ShowQuestions(ctx context.Context) {
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	cards := h.c.DB.SlackQuestions()
	ended, err := cards.ToEnd(ctx, h.c.Now(), questionsAtOnce)
	if err != nil && ctx.Err() == nil {
		slog.Error("slack.questions", "err", err)
	}
	for _, c := range ended {
		if ctx.Err() != nil {
			return
		}
		if err := h.endCard(ctx, keys.token, c); err != nil {
			slog.Warn("slack.question_not_ended", "question", c.Question, "err", err)
		}
	}
	conn, err := h.c.DB.Connectors().BySlug(ctx, h.c.Connector)
	if err != nil || !conn.Enabled || !slackSignIn(conn) {
		return
	}
	box := h.c.DB.Deliveries()
	if err := box.QueueOld(ctx, conn, h.c.TeamID, questionsAtOnce); err != nil && ctx.Err() == nil {
		slog.Error("slack.questions", "err", err)
	}
	if _, err := deliver.Pass(ctx, box.BySlack(conn, h.c.TeamID), notices{h, keys, conn}, h.c.Now, questionsAtOnce); err != nil && ctx.Err() == nil {
		slog.Error("slack.notices", "err", err)
	}
}

// notices is the Slack channel of internal/deliver: a notice goes to its
// person's direct messages with the app, a question that waits for them as
// its card.
type notices struct {
	h    *Handler
	keys secrets
	conn store.Connector
}

func (notices) Name() string { return "slack" }

// Send brings ns to their person as one message, in their direct messages
// with the app and nowhere else: a notice may say what is private to them.
// They must be the one person the Slack account To stands for, still let in,
// and allowed the connector. What is about a question comes alone.
func (c notices) Send(ctx context.Context, ns []deliver.Notice) error {
	n := ns[0]
	// Once posted it is recorded, also when the gateway stops now.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	h := c.h
	_, person, err := h.sender(ctx, n.To)
	if err != nil {
		return err
	}
	if person != n.Person {
		return errAmbiguous
	}
	pctx, err := h.c.Persons.PersonContext(ctx, person)
	if err != nil {
		return err
	}
	if !h.mayUse(pctx, c.conn) {
		return errors.New("slackbot: the person may not use the connector")
	}
	// A question is shown only to its person and only while it is open,
	// whatever ended it since the notice was taken.
	id, question := store.ItemQuestion(n.Item)
	var view workflowrun.PersonQuestion
	if question {
		if view, err = h.c.Questions.Question(pctx, id); err != nil || view.State != model.QuestionOpen {
			return err
		}
	}
	channel, err := h.directMessages(ctx, c.keys.token, n.To)
	if err != nil {
		return err
	}
	if !question || n.Kind != deliver.Waiting {
		_, _, err = h.api.post(ctx, c.keys.token, channel, "", h.noticeMessage(ns))
		return err
	}
	// A card posted already, by a gateway that could not record the notice
	// or by one of an earlier version, is not posted again.
	if first, err := h.c.DB.SlackQuestions().ToPost(ctx, id, h.c.Now(), replyTimeout); err != nil || !first {
		return err
	}
	ts, _, err := h.api.post(ctx, c.keys.token, channel, "", h.workflowCard(view, channel, c.keys.signing))
	if err != nil {
		return err
	}
	return h.c.DB.SlackQuestions().Posted(ctx, store.SlackCard{Question: id, Channel: channel, TS: ts})
}

// noticeMessage is ns as one message, one under the other.
func (h *Handler) noticeMessage(ns []deliver.Notice) message {
	var m message
	for i, n := range ns {
		text, blocks := h.noticeBlocks(n)
		if i > 0 {
			m.text += "\n"
		}
		m.text += text
		m.blocks = append(m.blocks, blocks...)
	}
	return m
}

// noticeBlocks are what kind of notice n is and who it comes from, its words
// as plain text, its due date and a link to it; and the same in one line.
func (h *Handler) noticeBlocks(n deliver.Notice) (string, []any) {
	var head []string
	if lead := deliver.Lead(n.Kind); lead != "" {
		head = append(head, lead+":")
	}
	if n.From != "" {
		head = append(head, deliver.AskedBy(n.From))
	}
	var blocks []any
	if len(head) > 0 {
		blocks = append(blocks, footnote(plain(strings.Join(head, " "))))
	}
	small := link(strings.TrimRight(h.c.PublicURL, "/")+n.Link, "Open it in "+h.c.Product)
	if !n.DueAt.IsZero() {
		small = slackDate("Due", n.DueAt) + " · " + small
	}
	blocks = append(blocks, section(n.Words), footnote(mrkdwn(small)))
	return escape(strings.Join(append(head, n.Words), " ")), blocks
}

// slackDate is what, then t as Slack shows a date in the reader's own time
// zone, falling back to UTC.
func slackDate(what string, t time.Time) string {
	return fmt.Sprintf("%s <!date^%d^{date_long} {time}|%s>", what, t.Unix(), t.UTC().Format("2 Jan 2006 15:04 UTC"))
}

// directMessages is the channel of user's direct messages with the app.
func (h *Handler) directMessages(ctx context.Context, token, user string) (string, error) {
	channel, err := h.api.open(ctx, token, user)
	if err != nil {
		return "", err
	}
	if !channelPattern.MatchString(channel) {
		return "", errors.New("slackbot: no direct message channel")
	}
	return channel, nil
}

// endCard has c say how its question ended, without buttons.
func (h *Handler) endCard(ctx context.Context, token string, c store.SlackCard) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
	defer cancel()
	q, err := h.c.DB.Questions().Get(ctx, c.Question)
	if err != nil {
		return err
	}
	if err := h.api.update(ctx, token, c.Channel, c.TS, endedCard(q.Text, q.State, q.Answer)); err != nil {
		return err
	}
	return h.c.DB.SlackQuestions().Ended(ctx, c.Question)
}

// workflowCard asks q of the person whose direct messages are channel, with
// buttons stamped with key.
func (h *Handler) workflowCard(q workflowrun.PersonQuestion, channel string, key []byte) message {
	head := deliver.AskedBy(deliver.Asker(q.Owner, q.Workflow, q.OwnerIsYou))
	blocks := []any{footnote(plain(head)), section(q.Question)}
	if q.Context != "" {
		blocks = append(blocks, section(q.Context))
	}
	button := func(action, words string) map[string]any {
		return map[string]any{"type": "button", "action_id": action, "text": plain(words), "value": stamp(key, action, channel, q.ID)}
	}
	var row, rows []any
	long := false
	for i, c := range q.Choices {
		action := WorkflowPick + strconv.Itoa(i)
		// A button cuts long words: those are shown whole beside it.
		long = long || utf8.RuneCountInString(c) > maxLabel
		row = append(row, button(action, brief(c, maxLabel)))
		beside := section(c)
		beside["accessory"] = button(action, "Choose")
		rows = append(rows, beside)
	}
	more := "Answer in your own words, or decline"
	switch {
	case len(q.Choices) == 0:
		more = "Open it in " + h.c.Product
		blocks = append(blocks,
			map[string]any{"type": "input", "block_id": workflowField, "label": plain("Your answer"), "element": map[string]any{
				"type": "plain_text_input", "action_id": workflowField, "multiline": true, "max_length": model.MaxAnswer}},
			map[string]any{"type": "actions", "elements": []any{button(WorkflowSend, "Send")}})
	case long:
		blocks = append(blocks, rows...)
	default:
		blocks = append(blocks, map[string]any{"type": "actions", "elements": row})
	}
	small := link(h.questionURL(q.ID), more)
	if q.DueAt != nil {
		small = slackDate("Answer by", *q.DueAt) + " · " + small
	}
	return message{text: escape(head + " " + q.Question), blocks: append(blocks, footnote(mrkdwn(small)))}
}

func (h *Handler) questionURL(id string) string {
	return strings.TrimRight(h.c.PublicURL, "/") + "/questions/" + id
}

// endedCard is the card of question once it ended in state.
func endedCard(question, state, answer string) message {
	said := map[string]string{
		model.QuestionAnswered:  "You answered: " + answer,
		model.QuestionDeclined:  "You declined to answer.",
		model.QuestionOverdue:   "This was not answered in time.",
		model.QuestionWithdrawn: "No answer is needed any more: the workflow was deleted.",
	}[state]
	return message{text: escape(question + "\n" + said), blocks: []any{section(question), section(said)}}
}

// answerWorkflow answers the question id, on the card ts, as the person
// whose Slack account is user: with the choice whose button action is, or
// with the words in state.
func (h *Handler) answerWorkflow(ctx context.Context, m Message, user, id, ts, action string, state map[string]map[string]filled) {
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return
	}
	m.Person = person
	pctx, ok := h.as(ctx, c, m)
	if !ok {
		return
	}
	q, err := h.c.Questions.Question(pctx, id)
	if err != nil {
		h.reply(ctx, m, escape(why(err)))
		return
	}
	if q.State == model.QuestionOpen {
		answer := strings.TrimSpace(state[workflowField][workflowField].Value)
		if n, pick := strings.CutPrefix(action, WorkflowPick); pick {
			i, err := strconv.Atoi(n)
			if err != nil || i < 0 || i >= len(q.Choices) {
				return
			}
			answer = q.Choices[i]
		}
		if answer == "" {
			h.reply(ctx, m, "Write your answer first, then press Send again.")
			return
		}
		err = h.c.Questions.Answer(pctx, id, answer, "slack")
		// It may have ended meanwhile: the card says how.
		now, rerr := h.c.Questions.Question(context.WithoutCancel(pctx), id)
		if rerr == nil {
			q = now
		}
		if err != nil && q.State == model.QuestionOpen {
			h.reply(ctx, m, escape(why(err)))
			return
		}
	}
	h.update(ctx, m, ts, endedCard(q.Question, q.State, q.Answer))
}
