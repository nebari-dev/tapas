package store

import (
	"context"
	"errors"
	"time"

	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// slackQuestionTries is how often the card of a question that ended is tried
// to be changed before it is left as it is: it may be gone from Slack.
const slackQuestionTries = 10

// SlackQuestions is the slack_questions table: the cards that show
// workflows' questions to people in Slack.
type SlackQuestions struct{ s *Store }

// SlackQuestions returns the slack_questions table.
func (s *Store) SlackQuestions() *SlackQuestions { return &SlackQuestions{s} }

// SlackCard is a card posted for a question.
type SlackCard struct{ Question, Channel, TS string }

// ErrCardHeld means another gateway is posting the question's card now.
var ErrCardHeld = errors.New("store: another gateway is posting the question's card")

// ToPost claims the question for the caller alone to post its card, for hold,
// on any replica of this version or the one before. It is false when the
// question has its card already, and ErrCardHeld while another has the claim.
func (x *SlackQuestions) ToPost(ctx context.Context, question string, now time.Time, hold time.Duration) (bool, error) {
	n, err := x.s.q.ClaimSlackQuestion(ctx, sqlcgen.ClaimSlackQuestionParams{QuestionID: question, HeldUntil: dbtime.From(now.Add(hold)), HeldUntil_2: dbtime.From(now)})
	if err != nil || n == 1 {
		return n == 1, err
	}
	has, err := x.s.q.HasSlackCard(ctx, question)
	if err == nil && has == 0 {
		err = ErrCardHeld
	}
	return false, err
}

// Posted records the card posted for a question ToPost claimed. The first
// one recorded stays.
func (x *SlackQuestions) Posted(ctx context.Context, c SlackCard) error {
	_, err := x.s.q.PostSlackQuestion(ctx, sqlcgen.PostSlackQuestionParams{Channel: c.Channel, Ts: c.TS, QuestionID: c.Question})
	return err
}

// ToEnd claims, each for one caller only and again after a longer wait
// each time (retryHold), at most limit cards of questions that are no
// longer open and not Ended. One tried slackQuestionTries times is left.
func (x *SlackQuestions) ToEnd(ctx context.Context, now time.Time, limit int) ([]SlackCard, error) {
	rows, err := x.s.q.ListEndedSlackQuestions(ctx, sqlcgen.ListEndedSlackQuestionsParams{HeldUntil: dbtime.From(now), Limit: int32(limit)})
	if err != nil {
		return nil, err
	}
	var out []SlackCard
	for _, r := range rows {
		if r.Tries >= slackQuestionTries {
			if err := x.Ended(ctx, r.QuestionID); err != nil {
				return out, err
			}
			continue
		}
		n, err := x.s.q.ClaimEndedSlackQuestion(ctx, sqlcgen.ClaimEndedSlackQuestionParams{HeldUntil: dbtime.From(now.Add(retryHold(r.Tries))), QuestionID: r.QuestionID, HeldUntil_2: dbtime.From(now)})
		if err != nil {
			return out, err
		}
		if n == 1 {
			out = append(out, SlackCard{Question: r.QuestionID, Channel: r.Channel, TS: r.Ts})
		}
	}
	return out, nil
}

// Ended records that the question's card says how it ended.
func (x *SlackQuestions) Ended(ctx context.Context, question string) error {
	_, err := x.s.q.EndSlackQuestion(ctx, question)
	return err
}
