package slackbot

import (
	"reflect"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/actions"
)

// jobEffects is what approving a job does that its settings do not say, as
// the browser words it.
const jobEffects = "Each service sees the calls as made by the account you connected. " +
	"This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls."

// shownOfJob are the fields of a job's plan that jobText shows, or that are a
// press away (Examples). One added later and not named here keeps the job
// from being approved in Slack.
var shownOfJob = map[reflect.Type][]string{
	reflect.TypeFor[actions.JobPlan](): {
		"Creates", "RunsAs", "Calls", "Rules", "DisplayName", "Settings", "Unshown", "Had",
		// Settings says these in words.
		"Template", "Schedule", "Command", "Secrets",
		"Examples",
	},
	reflect.TypeFor[actions.JobPlanHad]():     {"Calls", "Rules"},
	reflect.TypeFor[actions.JobPlanCall]():    {"Connector", "ConnectorName", "Tool", "Mode", "Unchecked"},
	reflect.TypeFor[actions.JobPlanRule]():    {"Template", "Tool", "Title", "Description"},
	reflect.TypeFor[actions.Change]():         {"Field", "From", "To"},
	reflect.TypeFor[actions.JobPlanExample](): nil,
}

// jobTitle asks for the job pl creates or changes in a line; "" when pl is
// not a job's, or does not say what the job is called.
func jobTitle(pl actions.Planned) string {
	if pl.Job == nil || pl.Job.DisplayName == "" {
		return ""
	}
	var services []string
	for _, c := range pl.Job.Calls {
		if !slices.Contains(services, c.ConnectorName) {
			services = append(services, c.ConnectorName)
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

// jobWords is what the job does in the words of the agent that proposed it
// (actions.WordsParam); "" when pl is not a job's.
func jobWords(pl actions.Planned) string {
	if pl.Job == nil {
		return ""
	}
	words, _ := cut(strings.TrimSpace(pl.Params[actions.WordsParam]), maxSection-10)
	return words
}

// callsText is what a job may call, a line each with its rules under it.
func callsText(calls []actions.JobPlanCall, rules []actions.JobPlanRule) string {
	var lines []string
	under := make([]bool, len(rules))
	// A rule names its tool in full, with the connector's short name.
	name := func(tool, connector string) string {
		return strings.ReplaceAll(strings.TrimPrefix(tool, connector+"__"), "_", " ")
	}
	for _, c := range calls {
		does := "writes"
		if c.Mode == "read" {
			does = "reads"
		}
		tool := name(c.Tool, c.Connector)
		lines = append(lines, "• "+c.ConnectorName+": "+tool+" ("+does+")")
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
// and the calls its runs then make unasked. why is a sentence on why the
// card does not show all of the job, which then is not approved in Slack; ""
// when it does.
func jobText(pl actions.Planned) (text, why string) {
	j := pl.Job
	if j == nil {
		return "", "This card cannot show the job."
	}
	var lines []string
	add := func(field, from, to string) {
		if from != "" {
			to = from + " → " + to
		}
		lines = append(lines, strings.ReplaceAll(field+": "+to, "\n", "\n    "))
	}
	words, title := strings.TrimSpace(pl.Params[actions.WordsParam]), jobTitle(pl)
	// given is what others wrote, before a line of it is moved in.
	given := []string{words, title, pl.Summary, pl.TargetName}
	for _, c := range j.Settings {
		add(c.Field, c.From, c.To)
		given = append(given, c.Field, c.From, c.To)
	}
	runsAs := "You"
	if j.RunsAs != pl.Owner {
		runsAs = j.RunsAs
	}
	add("Runs as", "", runsAs)
	calls := callsText(j.Calls, j.Rules)
	lines = append(lines, "", "Its runs make the calls below without asking you again. Any other call is refused.", calls)
	if !j.Creates {
		switch {
		case j.Had == nil:
			lines = append(lines, "", "Before this change it may make no calls.")
		case callsText(j.Had.Calls, j.Had.Rules) == calls:
			lines = append(lines, "", "It may make the same calls already.")
		default:
			lines = append(lines, "", "Before this change it may make these calls:", callsText(j.Had.Calls, j.Had.Rules))
		}
	}
	text = strings.Join(lines, "\n")
	switch {
	case len(j.Unshown) > 0:
		why = "This card cannot show " + andList(j.Unshown) + "."
	case pl.Action != actions.JobConnectors, len(j.Settings) == 0, title == "", len(j.Calls) == 0, runsAs != "You",
		len(pl.Changes) > 0, pl.Destructive, actions.Unlisted(j, shownOfJob):
		why = "This card cannot show all of the job."
	case words == "":
		why = "The agent did not say what the job does."
	case utf8.RuneCountInString(text)+utf8.RuneCountInString(words) > maxSection, utf8.RuneCountInString(title) > maxSection/2:
		why = "The job is too long for a card."
	case hides(text), slices.ContainsFunc(given, hides), slices.ContainsFunc(given, padded), padded(calls), strings.ContainsAny(title, "\n\t"):
		why = "The job has characters or blank space that a card does not show."
	}
	text, _ = cut(text, maxSection-10)
	return text, why
}

// jobWhy is jobText's why with a space after it, for the link that follows;
// "" when pl is not a job's.
func jobWhy(pl actions.Planned) string {
	if pl.Job == nil {
		return ""
	}
	_, why := jobText(pl)
	return escape(why) + " "
}
