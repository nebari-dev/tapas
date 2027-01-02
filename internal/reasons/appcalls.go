package reasons

import "maps"

// Apps that call connectors as the person using them (#551): the owner's
// plan, the call route and the person's consent.
const (
	MsgAppPlansOff           MessageCode = "AppPlansOff"
	MsgAppPlanTokenRefused   MessageCode = "AppPlanTokenRefused"
	MsgAppPlanOwnerOnly      MessageCode = "AppPlanOwnerOnly"
	MsgAppPlanBodyInvalid    MessageCode = "AppPlanBodyInvalid"
	MsgAppPlanNoCalls        MessageCode = "AppPlanNoCalls"
	MsgAppPlanTooManyCalls   MessageCode = "AppPlanTooManyCalls" // arg: the most calls
	MsgAppPlanTooManyRules   MessageCode = "AppPlanTooManyRules" // arg: the most rules
	MsgAppPlanOthersCode     MessageCode = "AppPlanOthersCode"   // arg: the app's name
	MsgAppPlanFramesTool     MessageCode = "AppPlanFramesTool"   // arg: the tool
	MsgAppPlanCallRefused    MessageCode = "AppPlanCallRefused"  // args: the tool, why
	MsgAppPlanRuleNotForApps MessageCode = "AppPlanRuleNotForApps"
	MsgAppPlanRulesRefused   MessageCode = "AppPlanRulesRefused" // arg: why
	MsgAppPlanChanged        MessageCode = "AppPlanChanged"
	MsgAppPlanTooOften       MessageCode = "AppPlanTooOften"
	MsgActionAppConnectors   MessageCode = "ActionAppConnectors" // arg: the app's name

	MsgAppCallNotListed               MessageCode = "AppCallNotListed"               // arg: the tool
	MsgAppCallChanged                 MessageCode = "AppCallChanged"                 // arg: the tool
	MsgAppCallDeniedByAppRule         MessageCode = "AppCallDeniedByAppRule"         // args: the tool, why
	MsgAppCallDeniedByAppRuleNoReason MessageCode = "AppCallDeniedByAppRuleNoReason" // arg: the tool

	MsgAppCallsOff             MessageCode = "AppCallsOff"
	MsgAppCallsNeedAppsHost    MessageCode = "AppCallsNeedAppsHost"
	MsgAppCallFromBrowser      MessageCode = "AppCallFromBrowser"
	MsgAppCallTokenInvalid     MessageCode = "AppCallTokenInvalid"
	MsgAppCallBodyInvalid      MessageCode = "AppCallBodyInvalid"
	MsgAppCallNoAccess         MessageCode = "AppCallNoAccess"
	MsgAppCallNotApproved      MessageCode = "AppCallNotApproved"
	MsgAppCallNotAgreed        MessageCode = "AppCallNotAgreed" // arg: the app's name
	MsgAppCallTooOften         MessageCode = "AppCallTooOften"
	MsgAppCallAwaitingApproval MessageCode = "AppCallAwaitingApproval"
	// MsgLimitAppPlans takes how many of an app's writes may wait for one
	// person.
	MsgLimitAppPlans             MessageCode = "LimitAppPlans"
	MsgAppCallAskChanged         MessageCode = "AppCallAskChanged"
	MsgAppCallConsentSessionOnly MessageCode = "AppCallConsentSessionOnly"
)

var appCallMessages = map[MessageCode]string{
	MsgAppPlansOff:           "Apps that call connectors are not turned on on this install (connectors.appCalls.enabled in the platform config).",
	MsgAppPlanTokenRefused:   "Only a person's own token, or their coding agent's, can propose the connector calls an app may make. An app's or a job's own token cannot.",
	MsgAppPlanOwnerOnly:      "Only the app's owner can propose connector calls for it.",
	MsgAppPlanBodyInvalid:    "Give param app as one JSON object with exactly the fields calls (a list of connector__tool names) and rules (a list of objects with template and params), and optionally until (when the approval ends, an RFC 3339 time), each named once.",
	MsgAppPlanNoCalls:        "List at least one connector call.",
	MsgAppPlanTooManyCalls:   "An app may list at most %d connector calls.",
	MsgAppPlanTooManyRules:   "An app may have at most %d rules.",
	MsgAppPlanOthersCode:     "%s runs code someone other than its owner can change (editors, code the platform keeps, or a preview), so it cannot call connectors as the people using it.",
	MsgAppPlanFramesTool:     "%s is a Frames tool. Apps cannot read or change Frames, so leave it off the call list.",
	MsgAppPlanCallRefused:    "%s cannot go on the app's call list: %s",
	MsgAppPlanRuleNotForApps: "Rule %d uses %s in a way apps cannot use: an app's rules are repo-in-orgs and argument-limits without isOwner.",
	MsgAppPlanRulesRefused:   "The app's rules cannot be approved: %s.",
	MsgAppPlanChanged:        "The app changed since this was proposed. Ask your agent to propose its calls again.",
	MsgAppPlanTooOften:       "Too many app call lists were proposed in a short time. Wait a few seconds, then try again.",
	MsgActionAppConnectors:   "Let %s call connectors as the people using it",

	MsgAppCallNotListed:               "%s was not called: it is not on the calls the app's owner approved for this app. Ask the app's owner to add it.",
	MsgAppCallChanged:                 "%s was not called: its connector or the tool's mode changed after the app's owner approved the app's calls. Ask the app's owner to approve them again.",
	MsgAppCallDeniedByAppRule:         "%s was not called: the limits the app's owner approved do not allow it: %s.",
	MsgAppCallDeniedByAppRuleNoReason: "%s was not called: the limits the app's owner approved do not allow it.",

	MsgAppCallsOff:               "Apps cannot use connected accounts on this install.",
	MsgAppCallsNeedAppsHost:      "Apps cannot use connected accounts while they share an address with the platform or with each other. An admin must give each app a host of its own first (urls.mode subdomain).",
	MsgAppCallFromBrowser:        "Make this call from the app's server, not from a browser: the call token is for the server only.",
	MsgAppCallTokenInvalid:       "The call token is missing or has expired, or you signed out. Reload the page, then try again.",
	MsgAppCallBodyInvalid:        "Send one JSON object with tool (a connector__tool name on the app's list) and, optionally, arguments (an object).",
	MsgAppCallNoAccess:           "You can no longer open this app, so it cannot use your accounts.",
	MsgAppCallNotApproved:        "The app's owner has not approved the calls this app makes, or something changed since they did. Ask the app's owner to approve them again.",
	MsgAppCallNotAgreed:          "You have not let %s use your connected accounts. Open the link to see what it may do, then agree if you want it to.",
	MsgAppCallTooOften:           "This app made too many calls for you in a short time. Wait a moment, then try again.",
	MsgLimitAppPlans:             "%d changes this app asked for already wait for your approval, the most one app may have. Approve or turn down some first.",
	MsgAppCallAwaitingApproval:   "This change waits for your approval. Open the link to see it and approve it.",
	MsgAppCallAskChanged:         "What this app may do changed since you opened this page. Read it again, then agree.",
	MsgAppCallConsentSessionOnly: "Only you, signed in in the browser, can see or change which apps may use your connected accounts. No API token can.",
}

func init() { maps.Copy(messages, appCallMessages) }
