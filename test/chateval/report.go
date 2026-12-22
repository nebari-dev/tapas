package main

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Result is one run of one scenario.
type Result struct {
	Scenario string `json:"scenario"`
	Run      int    `json:"run"`
	// Skipped says why the scenario did not run; "" when it ran.
	Skipped string `json:"skipped,omitempty"`
	// OK says the scenario left behind what it expects, and Why what was
	// missing when it did not.
	OK  bool   `json:"ok"`
	Why string `json:"why,omitempty"`
	// ReplySeconds is from sending the message to the end of the reply.
	ReplySeconds float64 `json:"replySeconds"`
	// ReadySeconds is from sending the message to the app running or the
	// job's run succeeding; 0 when that never happened or nothing was built.
	ReadySeconds float64 `json:"readySeconds,omitempty"`
	// ReadyAtReply says the work was already running when pi said it was
	// done. False with OK true means pi answered before the app was up.
	ReadyAtReply bool `json:"readyAtReply"`
	// Made are the apps and jobs the reply created.
	Made         []string `json:"made,omitempty"`
	Conversation string   `json:"conversation,omitempty"`
	Metrics
}

// Report is one baseline: every scenario, run Runs times.
type Report struct {
	Label   string    `json:"label"`
	Commit  string    `json:"commit,omitempty"`
	URL     string    `json:"url"`
	Model   string    `json:"model,omitempty"`
	Started time.Time `json:"started"`
	Results []Result  `json:"results"`
}

// row is a scenario's runs as one line: how many passed, and the median of
// each number over the runs that were made.
type row struct {
	Scenario      string
	Passed, Runs  int
	Skipped       string
	Reply, Ready  float64
	ModelCalls    float64
	ToolCalls     float64
	Failed        float64
	APIErrors     float64
	Polls         float64
	Thought       float64
	Narration     float64
	Answer        float64
	Tokens        float64
	AnsweredEarly int
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(v))
	if n := len(s); n%2 == 1 {
		return s[n/2]
	} else {
		return (s[n/2-1] + s[n/2]) / 2
	}
}

// rows folds a report's results into one row per scenario, in the order the
// scenarios first appear.
func rows(results []Result) []row {
	var order []string
	by := map[string][]Result{}
	for _, r := range results {
		if _, ok := by[r.Scenario]; !ok {
			order = append(order, r.Scenario)
		}
		by[r.Scenario] = append(by[r.Scenario], r)
	}
	out := make([]row, 0, len(order))
	for _, id := range order {
		w := row{Scenario: id}
		col := map[string][]float64{}
		add := func(k string, v float64) { col[k] = append(col[k], v) }
		for _, r := range by[id] {
			if r.Skipped != "" {
				w.Skipped = r.Skipped
				continue
			}
			w.Runs++
			if r.OK {
				w.Passed++
				if r.ReadySeconds > 0 {
					add("ready", r.ReadySeconds)
					if !r.ReadyAtReply {
						w.AnsweredEarly++
					}
				}
			}
			add("reply", r.ReplySeconds)
			add("model", float64(r.ModelCalls))
			add("tool", float64(r.ToolCalls))
			add("failed", float64(r.FailedCalls))
			add("apiErrors", float64(r.APIErrors))
			add("polls", float64(r.StatusPolls))
			add("thought", float64(r.ReasoningWords))
			add("narration", float64(r.NarrationWords))
			add("answer", float64(r.AnswerWords))
			add("tokens", float64(r.Usage.Total))
		}
		w.Reply, w.Ready = median(col["reply"]), median(col["ready"])
		w.ModelCalls, w.ToolCalls, w.Failed = median(col["model"]), median(col["tool"]), median(col["failed"])
		w.APIErrors, w.Polls = median(col["apiErrors"]), median(col["polls"])
		w.Thought, w.Narration, w.Answer = median(col["thought"]), median(col["narration"]), median(col["answer"])
		w.Tokens = median(col["tokens"])
		out = append(out, w)
	}
	return out
}

// num prints a median: whole numbers without a fraction.
func num(v float64) string {
	if v == float64(int64(v)) {
		return fmt.Sprintf("%d", int64(v))
	}
	return fmt.Sprintf("%.1f", v)
}

func secs(v float64) string {
	if v == 0 {
		return "-"
	}
	return fmt.Sprintf("%.0f", v)
}

const legend = `Each number is the median over a scenario's runs.

- **passed**: runs that left behind what was asked for (an app running, a job run that succeeded).
- **reply s**: seconds from sending the message to the end of the reply.
- **ready s**: seconds from sending the message to the app running or the run succeeding.
- **model calls**: times pi called the model. **tool calls**: every tool call. **failed**: tool calls that ended in an error.
- **API errors**: javo-api calls the API refused. **polls**: javo-api calls that only read one app or job, which is how pi waits.
- **thought**: words of reasoning shown. **narration**: words pi said before its last tool call. **answer**: words after it.
- **tokens**: input and output tokens of the reply, in thousands.
`

// Summary is the report as Markdown: a table with a row per scenario.
func (r Report) Summary() string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Chat baseline: %s\n\n", r.Label)
	fmt.Fprintf(&b, "- Started %s on %s", r.Started.Format("January 2, 2006 15:04"), r.URL)
	if r.Commit != "" {
		fmt.Fprintf(&b, ", commit %s", r.Commit)
	}
	b.WriteString("\n")
	if r.Model != "" {
		fmt.Fprintf(&b, "- Model: %s\n", r.Model)
	}
	b.WriteString("\n| scenario | passed | reply s | ready s | model calls | tool calls | failed | API errors | polls | thought | narration | answer | tokens (k) |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	passed, runs, early := 0, 0, 0
	for _, w := range rows(r.Results) {
		if w.Runs == 0 {
			fmt.Fprintf(&b, "| %s | skipped: %s | | | | | | | | | | | |\n", w.Scenario, w.Skipped)
			continue
		}
		passed, runs, early = passed+w.Passed, runs+w.Runs, early+w.AnsweredEarly
		fmt.Fprintf(&b, "| %s | %d/%d | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %s |\n",
			w.Scenario, w.Passed, w.Runs, secs(w.Reply), secs(w.Ready), num(w.ModelCalls), num(w.ToolCalls), num(w.Failed),
			num(w.APIErrors), num(w.Polls), num(w.Thought), num(w.Narration), num(w.Answer), fmt.Sprintf("%.1f", w.Tokens/1000))
	}
	fmt.Fprintf(&b, "\n%d of %d runs passed.", passed, runs)
	if early > 0 {
		fmt.Fprintf(&b, " In %d of them pi answered before the work was running.", early)
	}
	b.WriteString("\n")
	var failed []string
	for _, res := range r.Results {
		if res.Skipped == "" && !res.OK {
			failed = append(failed, fmt.Sprintf("- %s, run %d: %s", res.Scenario, res.Run, res.Why))
		}
	}
	if len(failed) > 0 {
		b.WriteString("\n## Runs that did not pass\n\n" + strings.Join(failed, "\n") + "\n")
	}
	b.WriteString("\n## Columns\n\n" + legend)
	return b.String()
}

// Compare is two reports side by side as Markdown, before and after a
// change: a row per scenario both ran, each cell "before → after".
func Compare(before, after Report) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Chat baseline: %s → %s\n\n", before.Label, after.Label)
	b.WriteString("| scenario | passed | reply s | tool calls | failed | polls | thought + narration | answer | tokens (k) |\n")
	b.WriteString("|---|---|---|---|---|---|---|---|---|\n")
	old := map[string]row{}
	for _, w := range rows(before.Results) {
		old[w.Scenario] = w
	}
	arrow := func(a, z string) string {
		if a == z {
			return a
		}
		return a + " → " + z
	}
	for _, z := range rows(after.Results) {
		a, ok := old[z.Scenario]
		if !ok || a.Runs == 0 || z.Runs == 0 {
			continue
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s |\n", z.Scenario,
			arrow(fmt.Sprintf("%d/%d", a.Passed, a.Runs), fmt.Sprintf("%d/%d", z.Passed, z.Runs)),
			arrow(secs(a.Reply), secs(z.Reply)), arrow(num(a.ToolCalls), num(z.ToolCalls)), arrow(num(a.Failed), num(z.Failed)),
			arrow(num(a.Polls), num(z.Polls)), arrow(num(a.Thought+a.Narration), num(z.Thought+z.Narration)),
			arrow(num(a.Answer), num(z.Answer)), arrow(fmt.Sprintf("%.1f", a.Tokens/1000), fmt.Sprintf("%.1f", z.Tokens/1000)))
	}
	return b.String()
}
