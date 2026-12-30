package chat_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/placementperuser"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/gatewaytest"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// homes holds a file per "<person> <path>".
type homes struct {
	chat.Homes
	files map[string]string
	// closed, when set, is how many more calls find the home not open yet.
	closed *atomic.Int32
}

func (h homes) opening() bool { return h.closed != nil && h.closed.Add(-1) >= 0 }

func (h homes) Put(_ context.Context, user, dir, name string, body io.Reader, _ int64) (string, error) {
	if h.opening() {
		return "", files.ErrHomeStarting
	}
	b, err := io.ReadAll(body)
	h.files[user+" "+dir+"/"+name] = string(b)
	return name, err
}

func (h homes) Open(_ context.Context, user, p string) (io.ReadCloser, files.FileInfo, error) {
	if h.opening() {
		return nil, files.FileInfo{}, files.ErrHomeStarting
	}
	text, ok := h.files[user+" "+p]
	if !ok {
		return nil, files.FileInfo{}, files.ErrNotFound
	}
	return io.NopCloser(strings.NewReader(text)), files.FileInfo{Name: p, Size: int64(len(text))}, nil
}

// withHomes is a chat over h, and the context and id of a person by name.
func withHomes(t *testing.T, h homes) (*chat.API, func(name string) (context.Context, string)) {
	db := storetest.New(t)
	people := db.People(store.IDRange{First: 100000, Last: 199999})
	auth := &authn.Authenticator{People: people, GroupsMaxAge: 24 * time.Hour}
	as := func(name string) (context.Context, string) {
		p, err := people.Ensure(context.Background(), store.Claims{Issuer: "https://idp.example", Subject: "u-" + name, Username: name})
		if err != nil {
			t.Fatal(err)
		}
		ctx, err := auth.PersonContext(context.Background(), p.Name)
		if err != nil {
			t.Fatal(err)
		}
		return ctx, p.Name
	}
	return &chat.API{
		DB: db, Log: slog.Default(), Homes: h,
		Namespaces: namespaces.New(placementperuser.New(config.Namespaces{Prefix: "javo"}), nil),
	}, as
}

// A home nobody used for a while is opened by the first call that needs
// it, which takes some seconds: a file is saved and read once it is open.
func TestFilesWaitForTheHomeToOpen(t *testing.T) {
	t.Parallel()
	h := homes{files: map[string]string{}, closed: &atomic.Int32{}}
	a, as := withHomes(t, h)
	alice, _ := as("alice")
	h.closed.Store(2)
	up, err := a.Upload(alice, "01890000-0000-7000-8000-000000000001", "clip.mov", 5, strings.NewReader("video"))
	if err != nil {
		t.Fatalf("not saved: %v", err)
	}
	h.closed.Store(2)
	body, _, err := a.OpenFile(alice, up.Path)
	if err != nil {
		t.Fatalf("not opened: %v", err)
	}
	defer body.Close()
	if b, _ := io.ReadAll(body); string(b) != "video" {
		t.Errorf("read %q", b)
	}
}

// A home that never opens is not waited for past the caller's time, and
// the error is not the one that says to wait.
func TestAHomeThatNeverOpensIsAnError(t *testing.T) {
	t.Parallel()
	h := homes{files: map[string]string{}, closed: &atomic.Int32{}}
	h.closed.Store(1 << 20)
	a, as := withHomes(t, h)
	alice, _ := as("alice")
	ctx, cancel := context.WithTimeout(alice, 100*time.Millisecond)
	defer cancel()
	_, err := a.Upload(ctx, "01890000-0000-7000-8000-000000000001", "clip.mov", 5, strings.NewReader("video"))
	var d *problem.Details
	if err == nil || errors.As(err, &d) {
		t.Errorf("answered %v", err)
	}
}

// A file is opened in the caller's own home only, and the read is audited.
func TestOpenFileReadsTheCallersOwnHome(t *testing.T) {
	t.Parallel()
	h := homes{files: map[string]string{}}
	a, as := withHomes(t, h)
	alice, aliceID := as("alice")
	bob, _ := as("bob")
	h.files[aliceID+" a.svg"] = "<svg/>"
	body, size, err := a.OpenFile(alice, "a.svg")
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	if b, _ := io.ReadAll(body); string(b) != "<svg/>" || size != 6 {
		t.Errorf("read %q, %d bytes", b, size)
	}
	if _, _, err := a.OpenFile(bob, "a.svg"); err == nil {
		t.Error("someone else's file was opened")
	}
	// The newest first: before it are the two people's own.
	events, err := a.DB.Audit().List(context.Background(), 10)
	if err != nil || len(events) == 0 || events[0].Action != "file.read" || events[0].ObjectOwner != aliceID {
		t.Errorf("audited %+v, %v", events, err)
	}
}

// Others may be given what is in the conversation's uploads and in the
// folders of the person's own apps, and no other file.
func TestWhichFilesOthersMayBeGiven(t *testing.T) {
	t.Parallel()
	h := homes{files: map[string]string{}}
	a, as := withHomes(t, h)
	alice, name := as("alice")
	_, bob := as("bob")
	h.files[name+" videos/app.py"] = "x"
	folder, script, top, git, others := gatewaytest.App(name, "chat"), gatewaytest.App(name, "videos"), gatewaytest.App(name, "top"), gatewaytest.App(name, "git"), gatewaytest.App(bob, "bobs")
	folder.File, script.File, top.File, others.File = "work/project", "videos/app.py", "top.ipynb", "taxes/app"
	git.File, git.Source = "taxes/app", &model.Source{URL: "https://git.example.com/a/b"}
	gatewaytest.Seed(t, a.DB, []any{gatewaytest.Template("t", "streamlit"), folder, script, top, git, others})
	for p, want := range map[string]bool{
		"chat-uploads/c1/clip.mp4": true, "chat-uploads/c2/pay.csv": false,
		"work/project/out/a.svg": true, "work/pay.csv": false,
		"videos/out.csv": true, "videos-old/pay.csv": false,
		"pay.csv": false, "taxes/app/pay.csv": false,
	} {
		if got, err := a.Within(alice, "c1", p); err != nil || got != want {
			t.Errorf("%s: %v %v", p, got, err)
		}
	}
}
