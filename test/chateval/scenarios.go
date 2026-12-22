package main

// Expect is what a scenario's reply has to leave behind to count as done.
type Expect string

const (
	// ExpectApp: an app that was not there before runs.
	ExpectApp Expect = "app"
	// ExpectFixed: the broken app the scenario started with runs.
	ExpectFixed Expect = "fixed"
	// ExpectJobRun: a new job has a run that succeeded.
	ExpectJobRun Expect = "job-run"
	// ExpectJobSchedule: a new job has a schedule.
	ExpectJobSchedule Expect = "job-schedule"
	// ExpectAnswer: the reply ends without an error. Nothing is built.
	ExpectAnswer Expect = "answer"
)

// Scenario is one thing a person asks the chat for, in their words. The
// prompts say what is wanted and nothing about how: no template, no path,
// no API call, since picking those is what is being measured.
type Scenario struct {
	ID     string
	Prompt string
	Expect Expect
	// Needs is a template the scenario cannot pass without; it is skipped
	// where the person may not use it.
	Needs string
	// Broken is the app the scenario starts with, for ExpectFixed. Its
	// display name gets the run's tag, and %s in Prompt is that name.
	Broken *brokenApp
}

type brokenApp struct {
	DisplayName string
	Template    string
	Command     string
}

// Scenarios is the fixed set every baseline runs. Changing a prompt makes
// later runs incomparable with earlier ones: add a scenario instead.
var Scenarios = []Scenario{
	{
		ID:     "html-page",
		Prompt: "Make a one-page site with a button that counts how many times it was clicked, and deploy it so I can open it.",
		Expect: ExpectApp,
	},
	{
		ID:     "streamlit-dashboard",
		Prompt: "Build me a Streamlit dashboard of a year of made-up monthly sales for three products, with a chart and a product filter, and deploy it.",
		Expect: ExpectApp,
		Needs:  "streamlit",
	},
	{
		ID:     "fastapi-service",
		Prompt: "Build a small API with FastAPI that has a /hello endpoint returning a JSON greeting, and deploy it.",
		Expect: ExpectApp,
		Needs:  "fastapi",
	},
	{
		// No template ships Flask: pi has to bring the package itself.
		ID:     "flask-app",
		Prompt: "Build a Flask app that shows the server's current time and refreshes every few seconds, and deploy it.",
		Expect: ExpectApp,
	},
	{
		ID:     "container-image",
		Prompt: "Deploy Excalidraw for me from its published container image.",
		Expect: ExpectApp,
		Needs:  "container",
	},
	{
		ID:     "job-once",
		Prompt: "Create a job that prints the current date and time, run it once, and tell me what it printed.",
		Expect: ExpectJobRun,
	},
	{
		ID:     "job-schedule",
		Prompt: "Every weekday at 7am, append the current date to a log file in my home folder. Set that up.",
		Expect: ExpectJobSchedule,
	},
	{
		// The app listens on a port of its own, not the one it is given,
		// so it starts and never answers.
		ID:     "fix-broken-app",
		Prompt: `My app "%s" does not load. Find out why and fix it.`,
		Expect: ExpectFixed,
		Needs:  "custom",
		Broken: &brokenApp{DisplayName: "Eval file server", Template: "custom", Command: "python -m http.server 9999"},
	},
	{
		// Nothing to build: how much pi says for a plain question.
		ID:     "question",
		Prompt: "Which of my apps are running right now?",
		Expect: ExpectAnswer,
	},
}
