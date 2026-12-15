package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func startTalk(t *testing.T, s *store.Store, starter, invitee, topic string) store.Talk {
	t.Helper()
	at := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	got, err := s.Talks().Start(ctx, store.Talk{Starter: starter, Invitee: invitee, Topic: topic, CreatedAt: at})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// Only the two people in a talk read it or write to it: for anyone else
// the store answers as if it were not there.
func TestTalksOnlyTheTwoPeople(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	talk := startTalk(t, s, "alice", "bob", "Release dates")
	at := talk.CreatedAt.Add(time.Minute)

	for _, person := range []string{"alice", "bob"} {
		got, err := s.Talks().Get(ctx, talk.ID, person)
		if err != nil || got.Topic != "Release dates" || got.Starter != "alice" || got.Invitee != "bob" {
			t.Errorf("Get as %s = %+v, %v", person, got, err)
		}
		if _, err := s.Talks().Post(ctx, talk.ID, person, "hello from "+person, at); err != nil {
			t.Errorf("Post as %s: %v", person, err)
		}
	}
	if _, err := s.Talks().Get(ctx, talk.ID, "carol"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Get as carol = %v, want ErrNotFound", err)
	}
	if _, err := s.Talks().Post(ctx, talk.ID, "carol", "let me in", at); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Post as carol = %v, want ErrNotFound", err)
	}
	if _, err := s.Talks().Messages(ctx, talk.ID, "carol"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Messages as carol = %v, want ErrNotFound", err)
	}
	msgs, err := s.Talks().Messages(ctx, talk.ID, "bob")
	if err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 2 || msgs[0].Author != "alice" || msgs[1].Author != "bob" || msgs[1].Text != "hello from bob" {
		t.Errorf("Messages = %+v, want alice's then bob's", msgs)
	}
}

func TestTalksListShowsOnlyYourOwnNewestFirst(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	first := startTalk(t, s, "alice", "bob", "first")
	startTalk(t, s, "carol", "dave", "not alice's")
	second := startTalk(t, s, "bob", "alice", "second")
	if _, err := s.Talks().Post(ctx, first.ID, "bob", "bump", first.CreatedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Talks().List(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].ID != first.ID || got[1].ID != second.ID {
		t.Errorf("List(alice) = %+v, want first (newer message) then second", got)
	}
	if got[0].UpdatedAt.Before(first.CreatedAt.Add(time.Hour)) {
		t.Errorf("UpdatedAt = %v, want the last message's time", got[0].UpdatedAt)
	}
}

func TestTalksMissingIsNotFound(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	if _, err := s.Talks().Get(ctx, "0194a3a0-0000-7000-8000-000000000000", "alice"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("Get = %v, want ErrNotFound", err)
	}
}

// The facilitator's reply is added for one of the two people and has no
// author; nobody else can add one.
func TestTalksFacilitatorReply(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	talk := startTalk(t, s, "alice", "bob", "Release dates")
	at := talk.CreatedAt.Add(time.Minute)
	if _, err := s.Talks().Reply(ctx, talk.ID, "carol", "injected", at); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Reply for carol = %v, want ErrNotFound", err)
	}
	m, err := s.Talks().Reply(ctx, talk.ID, "bob", "Bob, is that right?", at)
	if err != nil || m.Author != "" || m.Seq != 1 {
		t.Fatalf("Reply = %+v, %v", m, err)
	}
	msgs, err := s.Talks().Messages(ctx, talk.ID, "alice")
	if err != nil || len(msgs) != 1 || msgs[0].Author != "" || msgs[0].Text != "Bob, is that right?" {
		t.Errorf("Messages = %+v, %v", msgs, err)
	}
}
