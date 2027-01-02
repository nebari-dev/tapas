package slackbot_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/slackbot"
)

// weeklyJob is a new job that runs each Monday and may make one call, as its
// plan carries it.
func weeklyJob() actions.Planned {
	return actions.Planned{
		Proposal: actions.Proposal{Action: actions.JobConnectors, Target: "candidates-waiting", Owner: "alice", Params: map[string]string{
			"words": "Lists the candidates who wait for feedback and saves the list in your files.",
		}},
		TargetName: "candidates-waiting", Summary: "Create job candidates-waiting with the connector calls it may make",
		Job: &actions.JobPlan{
			Creates: true, RunsAs: "alice", Template: "jobs-python", Schedule: "0 9 * * 1 Europe/London", Command: "python agents/waiting/run.py",
			DisplayName: "Candidates waiting",
			Settings: []actions.Change{
				{Field: "Schedule", To: "Every Monday at 09:00 (Europe/London)"}, {Field: "Command", To: "python agents/waiting/run.py"},
				{Field: "Template", To: "jobs-python"}, {Field: "Secrets", To: "None"}, {Field: "API token", To: "None"},
			},
			Calls:    []actions.JobPlanCall{{Connector: "hiring", ConnectorName: "Hiring", Tool: "hiring__list_candidates", Mode: "read"}},
			Rules:    []actions.JobPlanRule{{Template: "max-calls-per-run", Tool: "hiring__list_candidates", Title: "At most 5 calls of hiring__list_candidates per run", Description: "d"}},
			Examples: []actions.JobPlanExample{{Title: "e", Tool: "hiring__list_candidates", Arguments: json.RawMessage(`{}`), Expect: "allowed"}},
		},
	}
}

// movedJob is weeklyJob, made already, run on Tuesday instead and allowed one
// more call, for a month longer.
func movedJob() actions.Planned {
	pl := weeklyJob()
	j := pl.Job
	j.Creates, pl.Params["words"] = false, "Runs the list on Tuesday and posts it."
	had, until := time.Date(2026, 12, 31, 18, 0, 0, 0, time.UTC), time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC)
	j.Had, j.Until = &actions.JobPlanHad{Calls: slices.Clone(j.Calls), Rules: slices.Clone(j.Rules), Until: &had}, &until
	j.Settings[0].From, j.Settings[0].To = j.Settings[0].To, "Every Tuesday at 08:30 (Europe/London)"
	j.Calls = append(j.Calls, actions.JobPlanCall{Connector: "chat", ConnectorName: "Chat", Tool: "chat__post", Mode: "write", Unchecked: true})
	j.Rules = append(j.Rules, actions.JobPlanRule{Template: "max-calls-per-run", Tool: "chat__post", Title: "At most 1 call of chat__post per run", Description: "d"})
	return pl
}

// A job is on its card whole, in plain words: what it does in its agent's
// words, when it runs and what, and, first of what matters, the calls it then
// makes unasked.
func TestAJobIsShownWholeOnItsCard(t *testing.T) {
	t.Parallel()
	const effects = "Each service sees the calls as made by the account you connected. " +
		"This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls."
	full := "<" + publicURL + "/approvals/p-1|See each call and rule in full>"
	for name, tc := range map[string]struct {
		pl   actions.Planned
		want []string
	}{
		"a new job": {weeklyJob(), []string{
			"*Approve this change?*",
			"Create the job Candidates waiting and let it call Hiring",
			"The agent's description, which nobody checked:",
			"Lists the candidates who wait for feedback and saves the list in your files.",
			"Schedule: Every Monday at 09:00 (Europe/London)",
			"Command: python agents/waiting/run.py",
			"Template: jobs-python",
			"Secrets: None",
			"API token: None",
			"Runs as: You",
			"",
			"Its runs make the calls below without asking you again. Any other call is refused.",
			"• Hiring: list candidates (reads)",
			"    At most 5 calls of list candidates per run",
			effects, "Asked by you, signed in", full,
		}},
		"a change": {movedJob(), []string{
			"*Approve this change?*",
			"Change the job Candidates waiting and let it call Hiring and Chat",
			"The agent's description, which nobody checked:",
			"Runs the list on Tuesday and posts it.",
			"Schedule:",
			"    Before: Every Monday at 09:00 (Europe/London)",
			"    After: Every Tuesday at 08:30 (Europe/London)",
			"Command: python agents/waiting/run.py",
			"Template: jobs-python",
			"Secrets: None",
			"API token: None",
			"Runs as: You",
			"",
			"Its runs make the calls below without asking you again. Any other call is refused.",
			"• Hiring: list candidates (reads)",
			"    At most 5 calls of list candidates per run",
			"• Chat: post (writes)",
			"    At most 1 call of post per run",
			"    What it sends is not checked. The job may send anything to this tool, up to the call limit.",
			"",
			"The approval ends on 31 Jan 2027, 18:00 UTC. From then on every call is refused until you approve a new plan.",
			"",
			"Before this change it may make these calls, until 31 Dec 2026, 18:00 UTC:",
			"• Hiring: list candidates (reads)",
			"    At most 5 calls of list candidates per run",
			effects, "Asked by you, signed in", full,
		}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, _ := withPlan(t, tc.pl)
			f.card()
			card := f.shown[1]
			if !slices.Equal(card.Notes, tc.want) {
				t.Errorf("card\n%s\nwant\n%s", strings.Join(card.Notes, "\n"), strings.Join(tc.want, "\n"))
			}
			if !slices.Equal(card.Buttons, []string{"Approve plan_approve", "Deny plan_deny"}) {
				t.Errorf("buttons %q", card.Buttons)
			}
		})
	}
}

// A call made with a shared account says so, and whose it is, in the title
// and the list, also when that alone changed; nothing then says that the
// account is the reader's.
func TestAJobsCardNamesTheSharedAccount(t *testing.T) {
	t.Parallel()
	pl := movedJob()
	pl.Job.Calls[1].Account = "Sales (sales@example.com)"
	pl.Job.Had.Calls = append(pl.Job.Had.Calls, pl.Job.Calls[1])
	pl.Job.Had.Calls[1].Account = ""
	f, _ := withPlan(t, pl)
	f.card()
	card := f.shown[1]
	for _, want := range []string{
		"Change the job Candidates waiting and let it call Hiring and Chat (shared account Sales (sales@example.com))",
		"• Chat (shared account Sales (sales@example.com)): post (writes)",
		"• Chat: post (writes)",
		"Each service sees the calls as made by the account you connected, or by the shared account named beside it. " +
			"This approval covers the command, not the contents of the files it runs. If a script changes later, the job keeps these calls.",
	} {
		if !slices.Contains(card.Notes, want) {
			t.Errorf("no line %q in\n%s", want, strings.Join(card.Notes, "\n"))
		}
	}
	if !slices.Equal(card.Buttons, []string{"Approve plan_approve", "Deny plan_deny"}) {
		t.Errorf("buttons %q", card.Buttons)
	}
}

// What a job could call before a change is said also when it is the same, or
// nothing.
func TestAChangedJobsCardSaysWhatItCouldCall(t *testing.T) {
	t.Parallel()
	same, nothing := movedJob(), movedJob()
	same.Job.Had = &actions.JobPlanHad{Calls: same.Job.Calls, Rules: same.Job.Rules}
	same.Job.Until, nothing.Job.Until = nil, nil
	nothing.Job.Had = nil
	// A script's own blank lines hide nothing.
	same.Job.Settings[1].To = "The bash script echo a\n\necho b\n"
	for want, pl := range map[string]actions.Planned{"It may make the same calls already.": same, "Before this change it may make no calls.": nothing} {
		if text, why := slackbot.JobText(pl); why != "" || !strings.HasSuffix(text, "\n\n"+want) {
			t.Errorf("%q, %q does not end with %q", text, why, want)
		}
	}
}

// A card says when the approval ends and when the one before did, also when
// only that changes.
func TestAJobsCardSaysWhenItsApprovalEnds(t *testing.T) {
	t.Parallel()
	jan, feb := time.Date(2027, 1, 31, 18, 0, 0, 0, time.UTC), time.Date(2027, 2, 28, 18, 0, 0, 0, time.FixedZone("x", 3600))
	const ends, never = "\n\nThe approval ends on 28 Feb 2027, 17:00 UTC. From then on every call is refused until you approve a new plan.", "\n\nThe approval has no end date."
	for name, tc := range map[string]struct {
		until, had *time.Time
		want       string
	}{
		"moved":   {&feb, &jan, ends + "\n\nIt may make the same calls already, until 31 Jan 2027, 18:00 UTC."},
		"added":   {&feb, nil, ends + "\n\nIt may make the same calls already, with no end date."},
		"removed": {nil, &jan, never + "\n\nIt may make the same calls already, until 31 Jan 2027, 18:00 UTC."},
		"none":    {nil, nil, "per run\n\nIt may make the same calls already."},
	} {
		pl := weeklyJob()
		pl.Job.Creates, pl.Job.Until = false, tc.until
		pl.Job.Had = &actions.JobPlanHad{Calls: pl.Job.Calls, Rules: pl.Job.Rules, Until: tc.had}
		if text, why := slackbot.JobText(pl); why != "" || !strings.HasSuffix(text, tc.want) {
			t.Errorf("%s: %q, %q does not end with %q", name, text, why, tc.want)
		}
	}
	created := weeklyJob()
	created.Job.Until = &feb
	if text, why := slackbot.JobText(created); why != "" || !strings.HasSuffix(text, ends) {
		t.Errorf("a new job: %q, %q does not end with %q", text, why, ends)
	}
}

// Approve and Deny decide a job as any change, once, and the card says what
// became of it.
func TestAJobIsDecidedOnItsCard(t *testing.T) {
	t.Parallel()
	const title = "Create the job Candidates waiting and let it call Hiring"
	for name, tc := range map[string]struct {
		action, decided, card string
		err                   error
	}{
		"approve": {slackbot.ApproveAction, "true slack", "Approved: " + title, nil},
		"deny":    {slackbot.DenyAction, "false slack", "Denied: " + title, nil},
		"changed": {slackbot.ApproveAction, "true slack", "Approved, but it failed: " + title + "\nThe job was changed.", problem.New(http.StatusConflict, "The job was changed.")},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f, fp := withPlan(t, weeklyJob())
			fp.err = tc.err
			v := f.card()
			for range 2 {
				f.press(click("T0001", "U0001", tc.action, v[tc.action]), nil)
			}
			if want := []string{f.alice + " " + tc.decided}; !slices.Equal(fp.decided, want) {
				t.Errorf("decided %v, want %v", fp.decided, want)
			}
			if got := f.updates[len(f.updates)-1]; got != "ts-2 "+tc.card {
				t.Errorf("card became %q", got)
			}
		})
	}
}

// A job its card cannot show whole has no Approve there: the card says why
// and links to where it is approved, and a press that says otherwise decides
// nothing.
func TestAJobTheCardCannotShowIsApprovedInTheBrowser(t *testing.T) {
	t.Parallel()
	const hidden, partly = "The job has characters or blank space that a card does not show.", "This card cannot show all of the job."
	for name, tc := range map[string]struct {
		change func(pl *actions.Planned)
		why    string
	}{
		"a long script": {func(pl *actions.Planned) {
			pl.Job.Settings[1].To = "The bash script " + strings.Repeat("echo hello\n", 300)
		}, "The job is too long for a card."},
		"a schedule with no words": {func(pl *actions.Planned) { pl.Job.Unshown = []string{"its schedule"} }, "This card cannot show its schedule."},
		"hidden characters":        {func(pl *actions.Planned) { pl.Job.Settings[1].To = "python a.py\u202e" }, hidden},
		"hidden in the words":      {func(pl *actions.Planned) { pl.Params["words"] = "Lists\u200b them" }, hidden},
		"hidden in the name":       {func(pl *actions.Planned) { pl.Job.DisplayName = "Li\u2800st" }, hidden},
		"a name of two lines":      {func(pl *actions.Planned) { pl.Job.DisplayName = "List\nSchedule: never" }, hidden},
		"pushed out of view":       {func(pl *actions.Planned) { pl.Job.Settings[1].To = "python a.py" + strings.Repeat(" ", 60) + "--all" }, hidden},
		"no words of its agent's":  {func(pl *actions.Planned) { delete(pl.Params, "words") }, "The agent did not say what the job does."},
		"planned before cards":     {func(pl *actions.Planned) { pl.Job.Settings = nil }, partly},
		"another person's rights":  {func(pl *actions.Planned) { pl.Job.RunsAs = "bob" }, partly},
		"fields besides the job's": {func(pl *actions.Planned) { pl.Changes = []actions.Change{{Field: "state", To: "gone"}} }, partly},
		"another action":           {func(pl *actions.Planned) { pl.Action = actions.Restart }, partly},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pl := weeklyJob()
			tc.change(&pl)
			f, fp := withPlan(t, pl)
			v := f.card()
			card := f.shown[1]
			if want := tc.why + " <" + publicURL + "/approvals/p-1|Review it in PowerShift to approve it>"; !slices.Equal(card.Buttons, []string{"Deny plan_deny"}) ||
				!slices.Contains(card.Notes, want) {
				t.Errorf("buttons %q, notes %q, want %q", card.Buttons, card.Notes, want)
			}
			// A card posted while the job was whole keeps its stamped button.
			fp.plan.Planned = weeklyJob()
			f.deliver(strings.Replace(dm("Ev0002", "T0001", "U0001", "again", nil), "1700000000.000100", "1700000000.000900", 1), nil)
			fp.plan.Planned = pl
			for _, b := range f.shown {
				if a := b.Values[slackbot.ApproveAction]; a != "" {
					f.press(click("T0001", "U0001", slackbot.ApproveAction, a), nil)
				}
			}
			if len(fp.decided) != 0 {
				t.Errorf("decided %v", fp.decided)
			}
			f.press(click("T0001", "U0001", slackbot.DenyAction, v[slackbot.DenyAction]), nil)
			if want := []string{f.alice + " false slack"}; !slices.Equal(fp.decided, want) {
				t.Errorf("decided %v, want %v", fp.decided, want)
			}
		})
	}
}

// Every field of a job's plan changes its card when it changes, or keeps the
// job from being approved there. A field added later that the card does not
// name fails this test, and is not approved in Slack until it does.
func TestNoFieldOfAJobsPlanGoesUnseen(t *testing.T) {
	t.Parallel()
	aside := map[string]string{
		"Template": "said in Settings", "Schedule": "said in Settings", "Command": "said in Settings", "Secrets": "said in Settings",
		"Examples":           "made up by the platform, a press away",
		"Rules.Template":     "said in the title",
		"Rules.Description":  "the title in more words, a press away",
		"Had.Rules.Template": "said in the title", "Had.Rules.Description": "the title in more words",
	}
	var walk func(v reflect.Value, path string, pl actions.Planned)
	text, _ := slackbot.JobText(movedJob())
	walk = func(v reflect.Value, path string, pl actions.Planned) {
		switch v.Kind() {
		case reflect.Pointer:
			walk(v.Elem(), path, pl)
			return
		case reflect.Struct:
			if at, ok := v.Interface().(time.Time); ok {
				defer v.Set(reflect.ValueOf(at))
				v.Set(reflect.ValueOf(at.Add(time.Hour)))
				if got, why := slackbot.JobText(pl); got == text && why == "" {
					t.Errorf("a change of %s is not on the card, which can still approve the job", path)
				}
				return
			}
			for i := range v.NumField() {
				at := strings.TrimPrefix(path+"."+v.Type().Field(i).Name, ".")
				if aside[at] == "" {
					walk(v.Field(i), at, pl)
				}
			}
			return
		case reflect.Slice:
			if v.Len() > 0 && v.Index(0).Kind() == reflect.Struct {
				walk(v.Index(0), path, pl)
				return
			}
		}
		was := reflect.New(v.Type()).Elem()
		was.Set(v)
		defer v.Set(was)
		switch v.Kind() {
		case reflect.String:
			v.SetString(v.String() + "x")
		case reflect.Bool:
			v.SetBool(!v.Bool())
		case reflect.Slice:
			v.Set(reflect.Append(v, reflect.ValueOf("x")))
		default:
			t.Fatalf("%s: say here how it changes", path)
		}
		if got, why := slackbot.JobText(pl); got == text && why == "" && path != "DisplayName" {
			t.Errorf("a change of %s is not on the card, which can still approve the job", path)
		}
	}
	pl := movedJob()
	walk(reflect.ValueOf(pl.Job), "", pl)
}

// No text in a value reads as a value before and one after, on the card of a
// job or of any other change: the lines that say so begin as no line of a
// value does.
func TestAValueCannotPoseAsAChange(t *testing.T) {
	t.Parallel()
	values := []string{
		"python a.py → python b.py", "python a.py\nBefore: python a.py\nAfter: python b.py", "python a.py\n    Before: python a.py\n    After: python b.py",
		"\n    Before: python a.py\n    After: python b.py",
	}
	for _, v := range values {
		job, other := weeklyJob(), restart()
		job.Job.Settings[1].To = v
		other.Changes = []actions.Change{{Field: "command", To: v}}
		jobText, _ := slackbot.JobText(job)
		otherText, _ := slackbot.ChangesText(other)
		for _, text := range []string{jobText, otherText} {
			for _, line := range strings.Split(text, "\n") {
				if strings.HasPrefix(strings.TrimSpace(line), "Before:") || strings.HasPrefix(strings.TrimSpace(line), "After:") {
					t.Errorf("%q reads as a change:\n%s", v, text)
				}
			}
		}
	}
	// A real one keeps its lines apart from those of its values.
	real := restart()
	real.Changes = []actions.Change{{Field: "command", From: "a\nAfter: b", To: "c"}}
	if text, _ := slackbot.ChangesText(real); text != "command:\n    Before: a\n    | After: b\n    After: c" {
		t.Errorf("a change reads %q", text)
	}
}

// Calls that would read the same but are not say what tells them apart: the
// connector's short name, its address, or the tool's own name.
func TestCallsThatReadTheSameAreToldApart(t *testing.T) {
	t.Parallel()
	call := func(slug, name, address, tool string) actions.JobPlanCall {
		return actions.JobPlanCall{Connector: slug, ConnectorName: name, Address: address, Tool: slug + "__" + tool, Mode: "read"}
	}
	a := call("hiring", "Hiring", "https://a.example.com/mcp", "list_all")
	for name, tc := range map[string]struct {
		calls, had  []actions.JobPlanCall
		title       string
		want, never []string
	}{
		"two connectors of one name": {
			calls: []actions.JobPlanCall{a, call("hiring2", "hiring ", "https://b.example.com/mcp", "list_all")},
			title: "Hiring and hiring  (hiring2)",
			want:  []string{"• Hiring: list all (reads)", "• hiring  (hiring2): list all (reads)"},
		},
		"one that has the name of another not on the card": {
			calls: []actions.JobPlanCall{call("hiring2", "Hiring", a.Address, "list_all")},
			title: "Hiring (hiring2)",
			want:  []string{"• Hiring (hiring2): list all (reads)"},
		},
		"one whose name has a letter that looks the same": {
			calls: []actions.JobPlanCall{call("hiring2", "H\u0456ring", a.Address, "list_all")},
			title: "H\u0456ring (hiring2)",
			want:  []string{"• H\u0456ring (hiring2): list all (reads)"},
		},
		"another short name and another address than before": {
			calls: []actions.JobPlanCall{call("hiring2", "Hiring", a.Address, "list_all")},
			had:   []actions.JobPlanCall{call("hiring2", "Hiring", "https://b.example.com/mcp", "list_all")},
			title: "Hiring (hiring2, https://a.example.com/mcp)",
			want: []string{"• Hiring (hiring2, https://a.example.com/mcp): list all (reads)",
				"• Hiring (hiring2, https://b.example.com/mcp): list all (reads)"},
		},
		"two tools": {
			calls: []actions.JobPlanCall{a, call("hiring", "Hiring", a.Address, "list all"), call("hiring", "Hiring", a.Address, "show_one")},
			title: "Hiring",
			want:  []string{"• Hiring: list_all (reads)", "• Hiring: list all (reads)", "• Hiring: show one (reads)"},
		},
		"another address than before": {
			calls: []actions.JobPlanCall{a}, had: []actions.JobPlanCall{call("hiring", "Hiring", "https://b.example.com/mcp", "list_all")},
			title: "Hiring (https://a.example.com/mcp)",
			want: []string{"• Hiring (https://a.example.com/mcp): list all (reads)", "Before this change it may make these calls:",
				"• Hiring (https://b.example.com/mcp): list all (reads)"},
			never: []string{"the same calls"},
		},
		"another tool than before": {
			calls: []actions.JobPlanCall{a}, had: []actions.JobPlanCall{call("hiring", "Hiring", a.Address, "list all")},
			title: "Hiring",
			want:  []string{"• Hiring: list_all (reads)", "• Hiring: list all (reads)"},
			never: []string{"the same calls"},
		},
		"nothing alike": {
			calls: []actions.JobPlanCall{a}, had: []actions.JobPlanCall{a}, title: "Hiring",
			want: []string{"• Hiring: list all (reads)", "It may make the same calls already."},
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			pl := weeklyJob()
			pl.Job.Calls, pl.Job.Rules = tc.calls, nil
			if tc.had != nil {
				pl.Job.Creates, pl.Job.Had = false, &actions.JobPlanHad{Calls: tc.had}
			}
			text, _ := slackbot.JobText(pl)
			lines := strings.Split(text, "\n")
			for _, w := range tc.want {
				if !slices.Contains(lines, w) {
					t.Errorf("no line %q in\n%s", w, text)
				}
			}
			for _, n := range tc.never {
				if strings.Contains(text, n) {
					t.Errorf("%q in\n%s", n, text)
				}
			}
			if got := slackbot.JobTitle(pl); !strings.HasSuffix(got, "and let it call "+tc.title) {
				t.Errorf("title %q, want it to call %q", got, tc.title)
			}
		})
	}
	// A rule that changed under the same title is not the same.
	pl := movedJob()
	pl.Job.Had.Calls, pl.Job.Had.Rules = pl.Job.Calls, slices.Clone(pl.Job.Rules)
	pl.Job.Had.Rules[0].Description = "another"
	if text, _ := slackbot.JobText(pl); strings.Contains(text, "the same calls") {
		t.Errorf("a changed rule reads as the same:\n%s", text)
	}
}
