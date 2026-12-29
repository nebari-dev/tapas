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

// slackQuestionHold is how long a card is held on its try'th try, counted
// from 0: a minute, then double each time, to an hour.
func slackQuestionHold(try int64) time.Duration {
	return min(time.Minute<<min(try, 6), time.Hour)
}

// SlackQuestions is the slack_questions table: the cards that show
// workflows' questions to people in Slack.
type SlackQuestions struct{ s *Store }

// SlackQuestions returns the slack_questions table.
func (s *Store) SlackQuestions() *SlackQuestions { return &SlackQuestions{s} }

// SlackQuestion is a question to show: who it asks, and their Slack account.
type SlackQuestion struct{ ID, Person, User string }

// SlackCard is a card posted for a question.
type SlackCard struct{ Question, Channel, TS string }

// ToPost claims at most limit open questions that have no card, of people
// with an active connection to the connector c made with a Slack account of
// team. Each is claimed by one caller only, on any replica; one not Posted
// is claimed again later, each time after a longer wait (slackQuestionHold),
// for as long as it is open.
func (x *SlackQuestions) ToPost(ctx context.Context, c Connector, team string, now time.Time, limit int) ([]SlackQuestion, error) {
	rows, err := x.s.q.ListQuestionsForSlack(ctx, sqlcgen.ListQuestionsForSlackParams{
		ConnectorID: c.ID, AccountTeam: team, Status: ConnectionActive, Resource: c.URL,
		HeldUntil: dbtime.From(now), Limit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	var out []SlackQuestion
	for _, r := range rows {
		n, err := x.s.q.ClaimSlackQuestion(ctx, sqlcgen.ClaimSlackQuestionParams{QuestionID: r.ID, HeldUntil: dbtime.From(now.Add(slackQuestionHold(r.Tries))), HeldUntil_2: dbtime.From(now)})
		if err != nil {
			return out, err
		}
		if n == 1 {
			out = append(out, SlackQuestion{ID: r.ID, Person: r.Person, User: r.AccountUser})
		}
	}
	return out, nil
}

// Posted records the card posted for a question.
func (x *SlackQuestions) Posted(ctx context.Context, c SlackCard) error {
	_, err := x.s.q.PostSlackQuestion(ctx, sqlcgen.PostSlackQuestionParams{Channel: c.Channel, Ts: c.TS, QuestionID: c.Question})
	return err
}

// ToEnd claims, as ToPost does, at most limit cards of questions that are no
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
		n, err := x.s.q.ClaimEndedSlackQuestion(ctx, sqlcgen.ClaimEndedSlackQuestionParams{HeldUntil: dbtime.From(now.Add(slackQuestionHold(r.Tries))), QuestionID: r.QuestionID, HeldUntil_2: dbtime.From(now)})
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
