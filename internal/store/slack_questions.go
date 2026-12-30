package store

import (
	"context"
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

// Posted records the card posted for a question.
func (x *SlackQuestions) Posted(ctx context.Context, c SlackCard) error {
	return x.s.q.PostSlackQuestion(ctx, sqlcgen.PostSlackQuestionParams{QuestionID: c.Question, Channel: c.Channel, Ts: c.TS})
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
