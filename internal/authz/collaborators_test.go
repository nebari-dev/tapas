package authz_test

import (
	"testing"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// collabApp is alice's app from a repository with bob as its collaborator,
// shared with carol only by name.
func collabApp(mayMerge bool) *model.App {
	a := ws(model.AccessRestricted, []string{carol.ID}, nil)
	a.Source = &model.Source{URL: "https://github.com/example-org/site"}
	a.Collaborators = []string{bob.ID}
	a.CollaboratorsMerge = mayMerge
	return a
}

// The collaborator role sits between "can open" and owner: a collaborator
// changes the app's code and nothing else of it; a viewer does neither.
func TestCollaboratorRole(t *testing.T) {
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
		{"collaborator changes code", bob, authz.ActChangeCode, collabApp(false), true, "collaborator", ""},
		{"admin changes code", admin, authz.ActChangeCode, collabApp(false), true, "platform-admin", ""},
		{"viewer is told only collaborators change code", carol, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgCollaboratorsOnly},
		{"stranger does not learn the app exists", stranger, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgAppNotFound},
		{"anonymous changes nothing", anon, authz.ActChangeCode, collabApp(false), false, "", reasons.MsgAppNotFound},

		{"owner manages collaborators", alice, authz.ActManageCollaborators, collabApp(false), true, "owner", ""},
		{"admin manages collaborators", admin, authz.ActManageCollaborators, collabApp(false), true, "platform-admin", ""},
		{"collaborator does not manage collaborators", bob, authz.ActManageCollaborators, collabApp(false), false, "", reasons.MsgCollaboratorsOwnerOnly},
		{"viewer does not manage collaborators", carol, authz.ActManageCollaborators, collabApp(false), false, "", reasons.MsgCollaboratorsOwnerOnly},
		{"stranger does not manage collaborators", stranger, authz.ActManageCollaborators, collabApp(false), false, "", reasons.MsgAppNotFound},

		{"owner merges", alice, authz.ActMergeChange, collabApp(false), true, "owner", ""},
		{"admin merges", admin, authz.ActMergeChange, collabApp(false), true, "platform-admin", ""},
		{"collaborator merges when the owner allows it", bob, authz.ActMergeChange, collabApp(true), true, "collaborator", ""},
		{"collaborator needs the owner's approval otherwise", bob, authz.ActMergeChange, collabApp(false), false, "", reasons.MsgMergeNeedsOwner},
		{"viewer never merges", carol, authz.ActMergeChange, collabApp(true), false, "", reasons.MsgCollaboratorsOnly},
		{"stranger never merges", stranger, authz.ActMergeChange, collabApp(true), false, "", reasons.MsgAppNotFound},

		// Being a collaborator grants none of the owner's own rights.
		{"collaborator does not manage the app", bob, authz.ActManageApp, collabApp(true), false, "", reasons.MsgAppNotFound},
		{"collaborator does not change sharing", bob, authz.ActShareApp, collabApp(true), false, "", reasons.MsgShareNotAllowed},
		{"collaborator does not widen sharing", bob, authz.ActWidenSharing, collabApp(true), false, "", reasons.MsgShareNotAllowed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := authz.Decide(tc.p, authz.RolesOf(tc.p, roleCfg), tc.act, authz.Object{App: tc.app, Template: tpl("Public", nil, nil)})
			if d.Allowed != tc.want || d.Via != tc.via || d.Code != tc.code {
				t.Fatalf("got allowed=%v via=%q code=%q, want %v %q %q", d.Allowed, d.Via, d.Code, tc.want, tc.via, tc.code)
			}
		})
	}
}

// A collaborator opens the live app like a person it is shared with, even
// while it is private, as far as its template lets an app be shared with
// named people; a template that hands out code running as the owner (an
// editor) never opens for a collaborator.
func TestCollaboratorOpensTheApp(t *testing.T) {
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
			if d.Allowed != tc.want || tc.want && d.Via != "collaborator" {
				t.Fatalf("got %+v, want allowed=%v via collaborator", d, tc.want)
			}
		})
	}
}

// The preview of bob's change runs as bob. It opens for him, for the owner
// of the app it previews and for its other collaborators, and for nobody
// the app is merely shared with: it runs code nobody has reviewed.
func TestCollaboratorsPreviewOpensForTheTeam(t *testing.T) {
	parent := collabApp(false)
	parent.ID = "parent-1"
	parent.Collaborators = []string{bob.ID, "erin-2a2a2a2a"}
	parent.Sharing = model.Sharing{Access: model.AccessSignedIn}
	preview := &model.App{ID: "kid-1", Owner: bob.ID, Template: "t", ParentID: parent.ID, PullNumber: 7, Sharing: model.Sharing{Access: model.AccessPrivate}}
	erin := authz.Principal{ID: "erin-2a2a2a2a", Groups: []string{"/org/members"}}
	for _, tc := range []struct {
		name string
		p    authz.Principal
		want bool
	}{
		{"its author", bob, true},
		{"the owner of the app", alice, true},
		{"another collaborator", erin, true},
		{"someone the app is shared with", carol, false},
		{"anonymous", anon, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := authz.Decide(tc.p, authz.RolesOf(tc.p, roleCfg), authz.ActOpenApp, authz.Object{App: preview, Parent: parent, Template: tpl("Public", nil, nil)})
			if d.Allowed != tc.want {
				t.Fatalf("got %+v, want allowed=%v", d, tc.want)
			}
		})
	}
	// Once bob no longer collaborates, the owner and the others still see
	// his preview until it goes; nobody new does.
	parent.Collaborators = []string{"erin-2a2a2a2a"}
	if d := authz.Decide(carol, authz.RolesOf(carol, roleCfg), authz.ActOpenApp, authz.Object{App: preview, Parent: parent, Template: tpl("Public", nil, nil)}); d.Allowed {
		t.Fatalf("carol opens it: %+v", d)
	}
}
