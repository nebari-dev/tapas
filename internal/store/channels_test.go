package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

func ensureChannel(t *testing.T, s *store.Store, owner, place string) model.Channel {
	t.Helper()
	c, err := s.Channels().Ensure(ctx, "javo-apps", owner, place, time.UnixMilli(1000))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// A person has one open space for a channel, theirs alone; once it is closed
// the next is another, and the closed one never opens again.
func TestAChannelsSpaceIsOnePersons(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	a := ensureChannel(t, s, "alice", "T1/C1")
	if again := ensureChannel(t, s, "alice", "T1/C1"); again.ID != a.ID || a.Owner != "alice" || a.Place != "T1/C1" || a.Closed() {
		t.Errorf("got %+v, then %+v", a, again)
	}
	for _, other := range []model.Channel{ensureChannel(t, s, "bob", "T1/C1"), ensureChannel(t, s, "alice", "T1/C2")} {
		if other.ID == a.ID {
			t.Errorf("%+v is shared", other)
		}
	}
	if err := s.Channels().Close(ctx, a.ID, time.UnixMilli(2000)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Channels().Get(ctx, a.ID); err != nil || !got.Closed() {
		t.Errorf("got %+v, %v", got, err)
	}
	if next := ensureChannel(t, s, "alice", "T1/C1"); next.ID == a.ID || next.Closed() {
		t.Errorf("after it closed: %+v", next)
	}
}

func TestAChannelsStatusAndUseAreKept(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ensureChannel(t, s, "alice", "T1/C1")
	if err := s.Channels().Use(ctx, c.ID, time.UnixMilli(5000)); err != nil {
		t.Fatal(err)
	}
	if err := s.Channels().SetStatus(ctx, c.ID, model.HomeStatus{ClaimName: "channel-x", Prepared: true}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Channels().Get(ctx, c.ID)
	if err != nil || got.UsedAt.UnixMilli() != 5000 || got.Status.ClaimName != "channel-x" || !got.Status.Prepared {
		t.Errorf("got %+v, %v", got, err)
	}
	if err := s.Channels().Delete(ctx, c.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Channels().Get(ctx, c.ID); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("after it was deleted: %v", err)
	}
}

// The app a channel's token makes is the channel's, whatever the request
// says; what anyone else makes is not.
func TestAnAppBelongsToTheChannelThatMadeIt(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ensureChannel(t, s, "alice", "T1/C1")
	for _, tc := range []struct {
		name  string
		actor model.Actor
		want  string
	}{
		{"there", model.Actor{Person: "alice", Token: "t1", Agent: "work", Channel: c.ID}, c.ID},
		{"private", model.Actor{Person: "alice", Token: "t2", Agent: "chat"}, ""},
	} {
		app, err := s.Apps().Create(ctx, tc.actor, newApp("alice", tc.name))
		if err != nil || app.Channel != tc.want {
			t.Errorf("%s: channel %q, %v; want %q", tc.name, app.Channel, err, tc.want)
		}
	}
}

// What anyone but the channel's own agent changes in an app of a channel
// closes the channel's space for good: the app writes where the channel
// reads. Starting, stopping, its size and who may open it do not.
func TestAPrivateChangeClosesTheChannel(t *testing.T) {
	t.Parallel()
	private := model.Actor{Person: "alice", Token: "t2", Agent: "chat"}
	owner := model.Actor{Person: "alice"}
	for _, tc := range []struct {
		name   string
		actor  func(channel string) model.Actor
		change func(*model.App) error
		closed bool
	}{
		{"a variable, by a private chat", nil, func(a *model.App) error { a.Env = []model.EnvVar{{Name: "A", Value: "b"}}; return nil }, true},
		{"its name, by a private chat", nil, func(a *model.App) error { a.DisplayName = "x"; return nil }, true},
		{"its file, by the person", func(string) model.Actor { return owner }, func(a *model.App) error { a.File = "b.py"; return nil }, true},
		{"its folders, by the person", func(string) model.Actor { return owner }, func(a *model.App) error {
			a.Folders = []model.FolderGrant{{Path: "x", Mode: "read"}}
			return nil
		}, true},
		{"its access, by the person", func(string) model.Actor { return owner }, func(a *model.App) error { a.ModelAccess = true; return nil }, true},
		{"another channel's", func(string) model.Actor {
			return model.Actor{Person: "alice", Token: "t3", Agent: "other", Channel: "other"}
		}, func(a *model.App) error { a.File = "b.py"; return nil }, true},
		{"its own agent's", func(c string) model.Actor {
			return model.Actor{Person: "alice", Token: "t1", Agent: "work", Channel: c}
		}, func(a *model.App) error { a.File = "b.py"; return nil }, false},
		{"a stop", nil, func(a *model.App) error { a.Paused = true; return nil }, false},
		{"its size", nil, func(a *model.App) error { a.Size = "large"; return nil }, false},
		{"who opens it", func(string) model.Actor { return owner }, func(a *model.App) error { a.Sharing.Access = model.AccessSignedIn; return nil }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			s := storetest.New(t)
			c := ensureChannel(t, s, "alice", "T1/C1")
			app, err := s.Apps().Create(ctx, model.Actor{Person: "alice", Token: "t1", Agent: "work", Channel: c.ID}, newApp("alice", "clock"))
			if err != nil {
				t.Fatal(err)
			}
			by := private
			if tc.actor != nil {
				by = tc.actor(c.ID)
			}
			after, err := s.Apps().UpdateSpec(ctx, by, app.ID, app.Version, tc.change)
			if err != nil || after.Channel != c.ID {
				t.Fatalf("channel %q, %v", after.Channel, err)
			}
			if got, err := s.Channels().Get(ctx, c.ID); err != nil || got.Closed() != tc.closed {
				t.Errorf("closed %v, %v; want %v", got.Closed(), err, tc.closed)
			}
		})
	}
}

// So does a secret given to one, which is beside its spec.
func TestASecretClosesTheChannel(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ensureChannel(t, s, "alice", "T1/C1")
	app, err := s.Apps().Create(ctx, model.Actor{Person: "alice", Channel: c.ID, Agent: "work"}, newApp("alice", "clock"))
	if err != nil {
		t.Fatal(err)
	}
	if app, err = s.Apps().SetEnv(ctx, model.Actor{Person: "alice"}, app.ID, app.Version, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Channels().Get(ctx, c.ID); got.Closed() {
		t.Error("closed by a change of nothing")
	}
	createSecret(t, s, "alice", "KEY")
	if _, err := s.Apps().SetEnv(ctx, model.Actor{Person: "alice"}, app.ID, app.Version, nil, []model.SecretBinding{{Env: "KEY", Secret: "KEY"}}); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Channels().Get(ctx, c.ID); err != nil || !got.Closed() {
		t.Errorf("not closed: %+v, %v", got, err)
	}
}

// An earlier version does not know the channel of an app, and would build it
// with the person's home: in its row the app is on a template that no
// version has, whoever writes it. Here it is on its own. One an earlier
// version has written lost its channel, and stays on that template.
func TestAnEarlierVersionCannotBuildAChannelsApp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ensureChannel(t, s, "alice", "T1/C1")
	there := model.Actor{Person: "alice", Token: "t1", Agent: "work", Channel: c.ID}
	app, err := s.Apps().Create(ctx, there, newApp("alice", "there"))
	if err != nil {
		t.Fatal(err)
	}
	own := app.Template
	inRow := func(when string) {
		t.Helper()
		var template string
		if err := s.DB().QueryRowContext(ctx, "SELECT template FROM apps WHERE id = '"+app.ID+"'").Scan(&template); err != nil {
			t.Fatal(err)
		}
		if template != "channel:"+own {
			t.Errorf("%s: its row has template %q", when, template)
		}
		if err := (&model.Template{Name: template}).Validate(); err == nil {
			t.Errorf("a template may be called %q", template)
		}
	}
	inRow("made")
	if app, err = s.Apps().UpdateSpec(ctx, there, app.ID, app.Version, func(a *model.App) error { a.File = "b.py"; return nil }); err != nil {
		t.Fatal(err)
	}
	inRow("changed")
	all, err := s.Apps().List(ctx, "alice", true)
	if err != nil || len(all) != 1 || all[0].Template != own || all[0].Channel != c.ID || app.Template != own {
		t.Fatalf("listed %+v, %v", all, err)
	}
	if _, err := s.DB().ExecContext(ctx, "UPDATE apps SET spec = '{}' WHERE id = '"+app.ID+"'"); err != nil {
		t.Fatal(err)
	}
	if app, err = s.Apps().Get(ctx, app.ID); err != nil || app.Template != "channel:"+own {
		t.Errorf("without its channel it is on %q, %v", app.Template, err)
	}
	if _, err = s.Apps().UpdateSpec(ctx, model.Actor{Person: "alice"}, app.ID, app.Version, func(a *model.App) error { a.File = "c.py"; return nil }); err != nil {
		t.Fatal(err)
	}
	inRow("changed again")
}

// The copy an app starts from while others may open it is kept with it, as
// long as anybody else may, and fixing one does not close the channel.
func TestTheFixedCopyIsKeptWhileOthersMayOpenTheApp(t *testing.T) {
	t.Parallel()
	s := storetest.New(t)
	c := ensureChannel(t, s, "alice", "T1/C1")
	app, err := s.Apps().Create(ctx, model.Actor{Person: "alice", Channel: c.ID}, &model.App{Namespace: "javo-apps", Name: "votes", Owner: "alice", Template: "streamlit", File: "votes/app.py"})
	if err != nil {
		t.Fatal(err)
	}
	share := func(sh model.Sharing, fixed string) {
		t.Helper()
		if app, err = s.Apps().UpdateSpec(ctx, model.Actor{Person: "alice"}, app.ID, app.Version, func(a *model.App) error {
			a.Sharing = sh
			if fixed != "" {
				a.FixedFiles = fixed
			}
			return nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	share(model.Sharing{Access: model.AccessRestricted, Users: []string{"bob"}}, "c1")
	share(model.Sharing{Access: model.AccessPublic}, "")
	if got, err := s.Apps().Get(ctx, app.ID); err != nil || got.FixedFiles != "c1" {
		t.Errorf("shared wider: %q, %v", got.FixedFiles, err)
	}
	if c, err := s.Channels().Get(ctx, c.ID); err != nil || c.Closed() {
		t.Errorf("sharing closed the channel: %v", err)
	}
	for _, sh := range []model.Sharing{{Access: model.AccessPrivate}, {Access: model.AccessRestricted}} {
		share(model.Sharing{Access: model.AccessPublic}, "c1")
		share(sh, "")
		if app.FixedFiles != "" {
			t.Errorf("nobody else may open it (%s), and it keeps %q", sh.Access, app.FixedFiles)
		}
	}
	// Its owner looks at a copy while nobody else may open it.
	if share(model.Sharing{Access: model.AccessPrivate}, model.NewCopy); app.FixedFiles != model.NewCopy {
		t.Errorf("while they look it starts from %q", app.FixedFiles)
	}
	if c, err := s.Channels().Get(ctx, c.ID); err != nil || c.Closed() {
		t.Errorf("looking closed the channel: %v", err)
	}
}
