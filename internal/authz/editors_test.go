package authz_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// collabApp is alice's app from a repository with bob as its editor,
// shared with carol only by name.
func collabApp(mayPublish bool) *model.App {
	a := ws(model.AccessRestricted, []string{carol.ID}, nil)
	a.Source = &model.Source{Managed: true}
	a.Editors = []string{bob.ID}
	a.EditorsPublish = mayPublish
	return a
}

// The editor role sits between "can open" and owner: an editor
// changes the app's code and nothing else of it; a viewer does neither.
func TestEditorRole(t *testing.T) {
	stranger := authz.Principal{ID: "dave-1f1f1f1f", Groups: []string{"/org/members"}}
	for _, tc := range []struct {
		name string
		p    authz.Principal
		act  authz.Action
		app  *model.App
		want bool
		via  string
		code reasons.MessageCode
	}{
		{"owner changes code", alice, authz.ActChangeCode, collabApp(false), true, "owner", ""},
		{"editor changes code", bob, authz.ActChangeCode, collabApp(false), true, "editor", ""},
		{"admin changes code", admin, authz.ActChangeCode, collabApp(false), true, "platform-admin", ""},
		{"viewer is told only editors change code", carol, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgEditorsOnly},
		{"stranger does not learn the app exists", stranger, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgAppNotFound},
		{"anonymous changes nothing", anon, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgAppNotFound},

		{"owner manages editors", alice, authz.ActManageEditors, collabApp(false), true, "owner", ""},
		{"admin manages editors", admin, authz.ActManageEditors, collabApp(false), true, "platform-admin", ""},
		{"editor does not manage editors", bob, authz.ActManageEditors, collabApp(false), false, "", reasons.MsgEditorsOwnerOnly},
		{"viewer does not manage editors", carol, authz.ActManageEditors, collabApp(false), false, "", reasons.MsgEditorsOwnerOnly},
		{"stranger does not manage editors", stranger, authz.ActManageEditors, collabApp(false), false, "", reasons.MsgAppNotFound},

		{"owner publishes", alice, authz.ActPublish, collabApp(false), true, "owner", ""},
		// Publishing deploys code that runs with the owner's secrets: the owner's
		// approval, never an admin's in their place.
		{"admin does not publish", admin, authz.ActPublish, collabApp(false), false, "", reasons.MsgPublishNeedsOwner},
		{"editor publishes when the owner allows it", bob, authz.ActPublish, collabApp(true), true, "editor", ""},
		{"editor needs the owner's approval otherwise", bob, authz.ActPublish, collabApp(false), false, "", reasons.MsgPublishNeedsOwner},
		{"viewer never publishes", carol, authz.ActPublish, collabApp(true), false, "", reasons.MsgEditorsOnly},
		{"stranger never publishes", stranger, authz.ActPublish, collabApp(true), false, "", reasons.MsgAppNotFound},

		// Being an editor grants none of the owner's own rights.
		{"editor does not manage the app", bob, authz.ActManageApp, collabApp(true), false, "", reasons.MsgAppNotFound},
		{"editor does not change sharing", bob, authz.ActShareApp, collabApp(true), false, "", reasons.MsgShareNotAllowed},
		{"editor does not widen sharing", bob, authz.ActWidenSharing, collabApp(true), false, "", reasons.MsgShareNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := authz.Decide(tc.p, authz.RolesOf(tc.p, roleCfg), tc.act, authz.Object{App: tc.app, Template: tpl("Public", nil, nil)})
			if d.Allowed != tc.want || d.Via != tc.via || d.Code != tc.code {
				t.Fatalf("got allowed=%v via=%q code=%q, want %v %q %q", d.Allowed, d.Via, d.Code, tc.want, tc.via, tc.code)
			}
		})
	}
}

// An editor opens the live app like a person it is shared with, even
// while it is private, as far as its template lets an app be shared with
// named people; a template that hands out code running as the owner (an
// editor) never opens for an editor.
func TestEditorOpensTheApp(t *testing.T) {
	editor := tpl("Restricted", nil, nil)
	editor.Spec.Kind = "vscode"
	for _, tc := range []struct {
		name   string
		access string
		t      *model.Template
		want   bool
	}{
		{"private app", model.AccessPrivate, tpl("Public", nil, nil), true},
		{"shared with others", model.AccessRestricted, tpl("Public", nil, nil), true},
		{"template capped at private", model.AccessPrivate, tpl("Private", nil, nil), false},
		{"code editor", model.AccessPrivate, editor, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := collabApp(false)
			app.Sharing = model.Sharing{Access: tc.access}
			d := authz.Decide(bob, authz.RolesOf(bob, roleCfg), authz.ActOpenApp, authz.Object{App: app, Template: tc.t})
			if d.Allowed != tc.want || tc.want && d.Via != "editor" {
				t.Fatalf("got %+v, want allowed=%v via editor", d, tc.want)
			}
		})
	}
}

// Where apps share an origin (one host, or path mode on an apps host), a
// page of an app with editors runs their code with whoever opens it:
// it opens for nobody there, its owner included, as a preview does.
func TestAppWithEditorsNeedsAnOriginOfItsOwn(t *testing.T) {
	for _, o := range []authz.Origin{{Shared: true}, {Shared: true, OneHost: true, AllowOneHost: true}} {
		for _, p := range []authz.Principal{alice, bob} {
			d, refusal := authz.OpenOn(p, authz.RolesOf(p, roleCfg), authz.Object{App: collabApp(false), Template: tpl("Public", nil, nil)}, o)
			if !d.Allowed || refusal != reasons.MsgEditedNeedsAppsHost {
				t.Errorf("%s on %+v: %+v refusal %q", p.Username, o, d, refusal)
			}
		}
	}
	if _, refusal := authz.OpenOn(alice, authz.RolesOf(alice, roleCfg), authz.Object{App: collabApp(false), Template: tpl("Public", nil, nil)}, authz.Origin{}); refusal != "" {
		t.Fatalf("own origin: %q", refusal)
	}
}

// A draft's preview, the owner's own included, opens for the owner and the
// editors of the app it previews, never through the app's sharing.
func TestDraftPreviewsOpenForTheTeam(t *testing.T) {
	parent := collabApp(false)
	parent.ID = "parent-1"
	parent.Sharing = model.Sharing{Access: model.AccessSignedIn}
	for _, author := range []string{alice.ID, bob.ID} {
		preview := &model.App{ID: "kid-" + author, Owner: author, Template: "t", ParentID: parent.ID, PullNumber: 1,
			Source: &model.Source{Managed: true, Ref: "abc"}, Sharing: model.Sharing{Access: model.AccessPrivate}}
		for _, tc := range []struct {
			p    authz.Principal
			want bool
		}{{alice, true}, {bob, true}, {carol, false}, {anon, false}} {
			d := authz.Decide(tc.p, authz.RolesOf(tc.p, roleCfg), authz.ActOpenApp, authz.Object{App: preview, Parent: parent, Template: tpl("Public", nil, nil)})
			if d.Allowed != tc.want {
				t.Errorf("draft by %s, %s opens: %+v, want %v", author, tc.p.Username, d, tc.want)
			}
		}
	}
}
