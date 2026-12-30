package slackbot

// BotScopes are the Slack app's bot token scopes: all that the app needs,
// so it is installed once. They are listed, with the same names, in the
// admin guide's app manifest (site/src/content/docs/admin/connectors.md)
// and in the Slack connector's setup text (internal/connectors/catalog);
// TestTheScopesAreCompleteAndDocumented checks both, and that every Web API
// method the code calls has its scope here. An app installed
// without files:write still answers, and links to files instead of posting
// them.
var BotScopes = []string{
	"app_mentions:read", // the app_mention event: a mention in a channel
	"channels:history",  // the message.channels event, and a public channel's thread (conversations.replies)
	"chat:write",        // replies, notes and cards: post, update, delete
	"files:read",        // a file sent or shared: files.info and its download
	"files:write",       // posting a file an answer links to in its thread
	"groups:history",    // the message.groups event, and a private channel's thread
	"im:history",        // the message.im event, and a direct message's thread
	"im:write",          // opening a direct message for a mention's answer
	"mpim:history",      // a group direct message's thread
	"users:read",        // the names of the people in a thread
}

// methodScopes are, for each Web API method the app calls, the scopes it
// needs: any one of them, by the kind of conversation. chat.getPermalink
// needs none.
var methodScopes = map[string][]string{
	"chat.postMessage":      {"chat:write"},
	"chat.update":           {"chat:write"},
	"chat.delete":           {"chat:write"},
	"chat.postEphemeral":    {"chat:write"},
	"chat.getPermalink":     {},
	"conversations.open":    {"im:write"},
	"conversations.replies": {"channels:history", "groups:history", "im:history", "mpim:history"},
	"users.info":            {"users:read"},
	"files.info":            {"files:read"},

	"files.getUploadURLExternal":   {"files:write"},
	"files.completeUploadExternal": {"files:write"},
}

// eventScopes are the scopes the app needs for what is not a method call:
// the events it subscribes to, and downloading a file.
var eventScopes = []string{"app_mentions:read", "channels:history", "groups:history", "im:history", "files:read"}
