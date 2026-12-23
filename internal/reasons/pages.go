package reasons

import "maps"

// Page is the copy of a page the app proxy shows a browser in place of an
// app: a heading of a few words, what happened in one or two plain
// sentences, and the one thing to do. Admin, when set, is one more line
// shown to platform admins only, on how the install lifts the refusal, and
// AdminDoc is the admin guide's page on it.
type Page struct {
	Title, What, Todo string
	Admin, AdminDoc   string
}

// adminGuide is the published admin guide.
const adminGuide = "https://javo.nebari.dev/admin/"

// ownAddresses is the platform admin's line on the refusals that go away
// when every app is served on an address of its own.
var ownAddresses = Page{
	Admin:    "You are a platform admin: this goes away once every app has its own address.",
	AdminDoc: adminGuide + "app-addresses/",
}

func withAdmin(p, admin Page) Page {
	p.Admin, p.AdminDoc = admin.Admin, admin.AdminDoc
	return p
}

var pages = map[MessageCode]Page{
	MsgAppNotFound: {Title: "App not found",
		What: "There is no app at this address that you can open. The link may be mistyped, or the app may be gone or not shared with you.",
		Todo: "Find the app in your list of apps."},
	MsgOwnerOnlyOpens: {Title: "Only the owner opens this app",
		What: "It runs code as its owner, with their files and secrets. You can still start, stop or delete it and see its logs.",
		Todo: "Ask the owner to show it to you."},
	MsgAdminOpenNeedsAppsHost: withAdmin(Page{Title: "Ask the owner to share this app",
		What: "Apps here share one address. On it, opening someone else's app with your admin rights could let its page act as you.",
		Todo: "Ask the owner to share the app with you, then open it again."}, ownAddresses),
	MsgPreviewNeedsAppsHost: withAdmin(Page{Title: "Previews do not open here",
		What: "A pull request's preview runs code that may not have been reviewed. Apps here share one address, where its page could act as you.",
		Todo: "Ask a platform admin to give every app its own address."}, ownAddresses),
	MsgEditedNeedsAppsHost: withAdmin(Page{Title: "This app does not open here",
		What: "Other people can change this app's code. Apps here share one address, where its page could act as you.",
		Todo: "Ask a platform admin to give every app its own address."}, ownAddresses),
	MsgSharedNeedsAppsHost: withAdmin(Page{Title: "Shared apps do not open here",
		What: "Apps here share this site's address, where a shared app's page could act as you.",
		Todo: "Ask the owner to show you the app."}, ownAddresses),
	MsgOpenedFromAnotherApp: {Title: "Open this app on its own",
		What: "An app cannot be opened from inside another app.",
		Todo: "Open it from its own address or from your list of apps."},
	MsgTooManyAppOpens: {Title: "Too many apps opened",
		What: "Too many apps were opened in a short time.",
		Todo: "Wait a moment, then try again."},
	MsgTicketExpired: {Title: "This link expired",
		What: "A link that opens an app works once, for a short time.",
		Todo: "Open the app again from your list of apps."},
	MsgServerError: {Title: "Something went wrong",
		What: "Something went wrong on our side.",
		Todo: "Try again in a moment."},
}

// PageFor is code's page; a code without one gets the server error's.
func PageFor(code MessageCode) Page {
	if p, ok := pages[code]; ok {
		return p
	}
	return pages[MsgServerError]
}

// AllPages returns a copy of every page, keyed by code.
func AllPages() map[MessageCode]Page { return maps.Clone(pages) }
