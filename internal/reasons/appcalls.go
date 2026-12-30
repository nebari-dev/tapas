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
)

var appCallMessages = map[MessageCode]string{
	MsgAppPlansOff:           "Apps that call connectors are not turned on on this install (connectors.apps.enabled in the platform config).",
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
}

func init() { maps.Copy(messages, appCallMessages) }
