package main

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

// Usage is a reply's token counts, as the chat's finish chunk gives them.
type Usage struct {
	Input     int `json:"inputTokens"`
	Output    int `json:"outputTokens"`
	Reasoning int `json:"reasoningTokens"`
	CacheRead int `json:"cacheReadTokens"`
	Total     int `json:"totalTokens"`
}

// Metrics is what one reply cost and how much of it the person had to read.
// The first group is about getting the work done, the second about how much
// pi said on the way.
type Metrics struct {
	// ModelCalls is how many times pi called the model (the stream's steps).
	ModelCalls int `json:"modelCalls"`
	// ToolCalls is every tool call, and Tools the same by tool name.
	ToolCalls int            `json:"toolCalls"`
	Tools     map[string]int `json:"tools,omitempty"`
	// FailedCalls are the tool calls that ended in an error.
	FailedCalls int `json:"failedCalls"`
	// APICalls are the bash calls that ran javo-api, APIErrors those the API
	// refused (javo-api prints "HTTP <status>"), and StatusPolls those that
	// only read one app or job, which is how pi waits for it.
	APICalls    int `json:"apiCalls"`
	APIErrors   int `json:"apiErrors"`
	StatusPolls int `json:"statusPolls"`
	// Changed are the apps and jobs the reply's javo-api calls changed or
	// started by name, as "app NAME" or "job NAME": one pi reused in place
	// of making a new one is the reply's work too.
	Changed []string `json:"changed,omitempty"`

	// ReasoningParts is how many "Thought" rows the reply has, and
	// ReasoningWords the words in them.
	ReasoningParts int `json:"reasoningParts"`
	ReasoningWords int `json:"reasoningWords"`
	// NarrationWords are the words pi said before its last tool call: what
	// the chat shows between steps. AnswerWords are the words after it.
	NarrationWords int `json:"narrationWords"`
	AnswerWords    int `json:"answerWords"`

	Usage        Usage  `json:"usage"`
	Model        string `json:"model,omitempty"`
	FinishReason string `json:"finishReason,omitempty"`
	// Error is the stream's error text, when the reply failed.
	Error string `json:"error,omitempty"`
	// Answer is the text after the last tool call, for reading a run back.
	Answer string `json:"answer,omitempty"`
}

// javoAPI matches a javo-api call in a bash command. poll matches one that
// only reads a single app or job: a GET of /api/workspaces/NAME or
// /api/jobs/NAME with nothing after the name.
var (
	javoAPI = regexp.MustCompile(`\bjavo-api\b`)
	poll    = regexp.MustCompile(`\bjavo-api\s+(?:GET\s+)?["']?/api/(?:workspaces|jobs)/[A-Za-z0-9$_{}-]+["']?(?:\s|$|[|;&)])`)
	// changed matches a write to one app or job by name: a restart, a new
	// command, a run. A DELETE is not work the reply leaves behind.
	changed   = regexp.MustCompile(`\bjavo-api\s+(?:POST|PUT|PATCH)\s+["']?/api/(workspaces|jobs)/([a-z0-9][a-z0-9-]*)(?:/|["']?(?:\s|$))`)
	refused   = regexp.MustCompile(`(?m)^HTTP [45]\d\d\b`)
	wordCount = func(s string) int { return len(strings.Fields(s)) }
)

// chunk is one record of the UI message stream. Only the fields read here.
type chunk struct {
	Type        string          `json:"type"`
	ID          string          `json:"id"`
	Delta       string          `json:"delta"`
	ToolCallID  string          `json:"toolCallId"`
	ToolName    string          `json:"toolName"`
	Input       json.RawMessage `json:"input"`
	Output      json.RawMessage `json:"output"`
	ErrorText   string          `json:"errorText"`
	Preliminary bool            `json:"preliminary"`
	Finish      string          `json:"finishReason"`
	Metadata    *struct {
		Usage *Usage `json:"usage"`
		Model string `json:"model"`
	} `json:"messageMetadata"`
}

// Meter reads a reply's stream chunk by chunk and counts.
type Meter struct {
	m Metrics
	// texts are the reply's text parts in the order they started, each with
	// how many tool calls had been made when it started.
	texts []*textPart
	byID  map[string]*textPart
	// api says which tool calls ran javo-api, by call id.
	api map[string]bool
	// reasoning is the text of the reasoning part being written.
	reasoning strings.Builder
}

type textPart struct {
	text  strings.Builder
	calls int
}

func NewMeter() *Meter {
	return &Meter{m: Metrics{Tools: map[string]int{}}, byID: map[string]*textPart{}, api: map[string]bool{}}
}

// Chunk counts one chunk of the stream: the JSON after "data: ". A line
// that is not JSON is ignored.
func (r *Meter) Chunk(data []byte) {
	var c chunk
	if json.Unmarshal(data, &c) != nil {
		return
	}
	switch c.Type {
	case "start-step":
		r.m.ModelCalls++
	case "reasoning-start":
		r.m.ReasoningParts++
	case "reasoning-delta":
		r.reasoning.WriteString(c.Delta)
	case "reasoning-end":
		r.m.ReasoningWords += wordCount(r.reasoning.String())
		r.reasoning.Reset()
	case "text-start":
		r.text(c.ID)
	case "text-delta":
		r.text(c.ID).text.WriteString(c.Delta)
	case "tool-input-available":
		r.m.ToolCalls++
		r.m.Tools[c.ToolName]++
		if cmd := command(c.Input); c.ToolName == "bash" && javoAPI.MatchString(cmd) {
			r.api[c.ToolCallID] = true
			r.m.APICalls++
			if poll.MatchString(cmd) {
				r.m.StatusPolls++
			}
			for _, m := range changed.FindAllStringSubmatch(cmd, -1) {
				what := "app " + m[2]
				if m[1] == "jobs" {
					what = "job " + m[2]
				}
				if !slices.Contains(r.m.Changed, what) {
					r.m.Changed = append(r.m.Changed, what)
				}
			}
		}
	case "tool-output-error":
		r.m.FailedCalls++
		if r.api[c.ToolCallID] && refused.MatchString(c.ErrorText) {
			r.m.APIErrors++
		}
	case "tool-output-available":
		// A call held for approval says so first; its result comes after.
		if !c.Preliminary && r.api[c.ToolCallID] && refused.MatchString(outputText(c.Output)) {
			r.m.APIErrors++
		}
	case "error":
		r.m.Error = c.ErrorText
	case "message-metadata", "finish":
		if c.Metadata != nil {
			if c.Metadata.Model != "" {
				r.m.Model = c.Metadata.Model
			}
			if c.Metadata.Usage != nil {
				r.m.Usage = *c.Metadata.Usage
			}
		}
		if c.Type == "finish" {
			r.m.FinishReason = c.Finish
		}
	}
}

func (r *Meter) text(id string) *textPart {
	p, ok := r.byID[id]
	if !ok {
		p = &textPart{calls: r.m.ToolCalls}
		r.byID[id] = p
		r.texts = append(r.texts, p)
	}
	return p
}

// Metrics is the count so far. Text that started before the last tool call
// is narration; text after it is the answer.
func (r *Meter) Metrics() Metrics {
	m := r.m
	// A reply that stopped while pi reasoned has no reasoning-end.
	m.ReasoningWords += wordCount(r.reasoning.String())
	var answer []string
	for _, p := range r.texts {
		if p.calls < m.ToolCalls {
			m.NarrationWords += wordCount(p.text.String())
			continue
		}
		m.AnswerWords += wordCount(p.text.String())
		answer = append(answer, strings.TrimSpace(p.text.String()))
	}
	m.Answer = strings.Join(answer, "\n\n")
	return m
}

// command is the command of a bash call's input.
func command(input json.RawMessage) string {
	var in struct {
		Command string `json:"command"`
	}
	_ = json.Unmarshal(input, &in)
	return in.Command
}

// outputText is the text of a tool call's output: {"content":[{"type":"text","text":...}]}.
func outputText(output json.RawMessage) string {
	var out struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(output, &out)
	var b strings.Builder
	for _, c := range out.Content {
		b.WriteString(c.Text)
	}
	return b.String()
}
