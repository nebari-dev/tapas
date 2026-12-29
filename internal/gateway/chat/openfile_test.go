package chat_test

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/features/placementperuser"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/namespaces"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/store/storetest"
)

// homes holds a file per "<person> <path>".
type homes struct {
	chat.Homes
	files map[string]string
}

func (h homes) Open(_ context.Context, user, p string) (io.ReadCloser, files.FileInfo, error) {
	text, ok := h.files[user+" "+p]
	if !ok {
		return nil, files.FileInfo{}, files.ErrNotFound
	}
	return io.NopCloser(strings.NewReader(text)), files.FileInfo{Name: p, Size: int64(len(text))}, nil
}

// A file is opened in the caller's own home only, and the read is audited.
func TestOpenFileReadsTheCallersOwnHome(t *testing.T) {
	t.Parallel()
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
	alice, aliceID := as("alice")
	bob, _ := as("bob")
	a := &chat.API{
		DB: db, Log: slog.Default(), Homes: homes{files: map[string]string{aliceID + " a.svg": "<svg/>"}},
		Namespaces: namespaces.New(placementperuser.New(config.Namespaces{Prefix: "javo"}), nil),
	}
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
	events, err := db.Audit().List(context.Background(), 10)
	if err != nil || len(events) == 0 || events[0].Action != "file.read" || events[0].ObjectOwner != aliceID {
		t.Errorf("audited %+v, %v", events, err)
	}
}
