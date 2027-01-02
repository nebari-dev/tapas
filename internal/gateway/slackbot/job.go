package slackbot

import (
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/reasons"
)

// jobEffects is what approving a job does that its settings do not say, as
// the browser words it.
func jobEffects(j *actions.JobPlan) string {
	by := "the account you connected"
	if j != nil && slices.ContainsFunc(j.Calls, func(c actions.JobPlanCall) bool { return c.Account != "" }) {
		by += ", or by the shared account named beside it"
	}
	return "Each service sees the calls as made by " + by + ". " +
		"This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls."
}

// shownOfJob are the fields of a job's plan that jobText shows, or that are a
// press away (Examples). One added later and not named here keeps the job
// from being approved in Slack.
var shownOfJob = map[reflect.Type][]string{
	reflect.TypeFor[actions.JobPlan](): {
		"Creates", "RunsAs", "Calls", "Rules", "DisplayName", "Settings", "Unshown", "Had", "Until",
		// Settings says these in words.
		"Template", "Schedule", "Command", "Secrets",
		"Examples",
	},
	reflect.TypeFor[actions.JobPlanHad]():     {"Calls", "Rules", "Until"},
	reflect.TypeFor[actions.JobPlanCall]():    {"Connector", "ConnectorName", "Address", "Account", "Tool", "Mode", "Unchecked"},
	reflect.TypeFor[actions.JobPlanRule]():    {"Template", "Tool", "Title", "Description"},
	reflect.TypeFor[actions.Change]():         {"Field", "From", "To"},
	reflect.TypeFor[actions.JobPlanExample](): nil,
	reflect.TypeFor[time.Time]():              nil,
}

// jobTitle asks for the job pl creates or changes in a line; "" when pl is
// not a job's, or does not say what the job is called.
func jobTitle(pl actions.Planned) string {
	if pl.Job == nil || pl.Job.DisplayName == "" {
		return ""
	}
	var services []string
	names := callNamesOf(pl.Job)
	for _, c := range pl.Job.Calls {
		if n := names.connector(c); !slices.Contains(services, n) {
			services = append(services, n)
		}
	}
	do := "Change"
	if pl.Job.Creates {
		do = "Create"
	}
	return do + " the job " + pl.Job.DisplayName + " and let it call " + andList(services)
}

// andList is s as "a, b and c".
func andList(s []string) string {
	if len(s) < 2 {
		return strings.Join(s, "")
	}
	return strings.Join(s[:len(s)-1], ", ") + " and " + s[len(s)-1]
}

// callNames names the calls on a job's card, those it may make now and those
// it could before: two that would read the same but are not each say more.
type callNames []actions.JobPlanCall

func callNamesOf(j *actions.JobPlan) callNames {
	if j.Had == nil {
		return j.Calls
	}
	return slices.Concat(j.Calls, j.Had.Calls)
}

// alike reports whether a and b read the same: letter case and spaces aside.
func alike(a, b string) bool {
	return strings.EqualFold(strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " "))
}

// connector is what c's connector is called: its name, with its short name,
// which no other connector has, beside it when the two differ, its address
// when it had another before, and the shared account c is made with.
func (n callNames) connector(c actions.JobPlanCall) string {
	var more []string
	if !strings.EqualFold(c.Connector, c.ConnectorName) {
		more = append(more, c.Connector)
	}
	if slices.ContainsFunc(n, func(o actions.JobPlanCall) bool { return o.Connector == c.Connector && o.Address != c.Address }) {
		more = append(more, c.Address)
	}
	if c.Account != "" {
		more = append(more, "shared account "+c.Account)
	}
	if len(more) == 0 {
		return c.ConnectorName
	}
	return c.ConnectorName + " (" + strings.Join(more, ", ") + ")"
}

// tool is c's tool in words, or its own name when another of the connector's
// has the same words.
func (n callNames) tool(c actions.JobPlanCall) string {
	own := func(c actions.JobPlanCall) string { return strings.TrimPrefix(c.Tool, c.Connector+"__") }
	words := func(c actions.JobPlanCall) string { return strings.ReplaceAll(own(c), "_", " ") }
	if slices.ContainsFunc(n, func(o actions.JobPlanCall) bool {
		return o.Connector == c.Connector && o.Tool != c.Tool && alike(words(o), words(c))
	}) {
		return own(c)
	}
	return words(c)
}

// callsText is what a job may call, a line each with its rules under it.
func callsText(names callNames, calls []actions.JobPlanCall, rules []actions.JobPlanRule) string {
	var lines []string
	under := make([]bool, len(rules))
	for _, c := range calls {
		does := "writes"
		if c.Mode == "read" {
			does = "reads"
		}
		// A rule names its tool in full, with the connector's short name.
		tool := names.tool(c)
		lines = append(lines, "• "+names.connector(c)+": "+tool+" ("+does+")")
		for i, r := range rules {
			if r.Tool == c.Tool {
				under[i] = true
				lines = append(lines, "    "+strings.ReplaceAll(r.Title, c.Tool, tool))
			}
		}
		if c.Unchecked {
			lines = append(lines, "    What it sends is not checked. The job may send anything to this tool, up to the call limit.")
		}
	}
	for i, r := range rules {
		if !under[i] {
			lines = append(lines, "• "+r.Title)
		}
	}
	return strings.Join(lines, "\n")
}

// jobText is what a card shows of the job pl creates or changes, under its
// title and its agent's words: each setting, what it was before a change,
// the calls its runs then make unasked and when that approval ends. why is a
// sentence on why the card does not show all of the job, which then is not
// approved in Slack; "" when it does.
func jobText(pl actions.Planned) (text runs, why string) {
	j := pl.Job
	if j == nil {
		return nil, "This card cannot show the job."
	}
	line := func(s string) { text = append(text, run{text: s + "\n"}) }
	words, title := wordsOf(pl), jobTitle(pl)
	// given is what others wrote, before a line of it is moved in.
	given := []string{words, title, pl.Summary, pl.TargetName}
	for _, c := range j.Settings {
		text = append(append(text, changeText(c)...), run{text: "\n"})
		given = append(given, c.Field, c.From, c.To)
	}
	runsAs := "You"
	if j.RunsAs != pl.Owner {
		runsAs = j.RunsAs
	}
	text = append(append(text, changeText(actions.Change{Field: "Runs as", To: runsAs})...), run{text: "\n"})
	names := callNamesOf(j)
	calls := callsText(names, j.Calls, j.Rules)
	line("\nIts runs make the calls below without asking you again. Any other call is refused.\n" + calls)
	given = append(given, calls)
	var hadUntil *time.Time
	if j.Had != nil {
		hadUntil = j.Had.Until
	}
	switch {
	case j.Until != nil:
		line("\nThe approval ends on " + reasons.FormatWhen(*j.Until) + ". From then on every call is refused until you approve a new plan.")
	case hadUntil != nil:
		line("\nThe approval has no end date.")
	}
	if !j.Creates {
		hadEnds := ""
		switch {
		case hadUntil != nil:
			hadEnds = ", until " + reasons.FormatWhen(*hadUntil)
		case j.Until != nil:
			hadEnds = ", with no end date"
		}
		switch {
		case j.Had == nil:
			line("\nBefore this change it may make no calls.")
		case slices.Equal(j.Had.Calls, j.Calls) && slices.Equal(j.Had.Rules, j.Rules):
			line("\nIt may make the same calls already" + hadEnds + ".")
		default:
			had := callsText(names, j.Had.Calls, j.Had.Rules)
			line("\nBefore this change it may make these calls" + hadEnds + ":\n" + had)
			given = append(given, had)
		}
	}
	last := &text[len(text)-1]
	last.text = strings.TrimSuffix(last.text, "\n")
	switch {
	case len(j.Unshown) > 0:
		why = "This card cannot show " + andList(j.Unshown) + "."
	case pl.Action != actions.JobConnectors, len(j.Settings) == 0, title == "", len(j.Calls) == 0, runsAs != "You",
		len(pl.Changes) > 0, pl.Destructive, actions.Unlisted(j, shownOfJob):
		why = "This card cannot show all of the job."
	case words == "":
		why = "The agent did not say what the job does."
	case utf8.RuneCountInString(text.String())+utf8.RuneCountInString(words) > maxSection, utf8.RuneCountInString(title) > maxSection/2:
		why = "The job is too long for a card."
	case hides(text.String()), slices.ContainsFunc(given, hides), slices.ContainsFunc(given, padded), strings.ContainsAny(title, "\n\t"):
		why = "The job has characters or blank space that a card does not show."
	case slices.ContainsFunc(given, looksBold):
		why = "The job has letters that look like the card's own bold."
	}
	return text.fitting(), why
}
