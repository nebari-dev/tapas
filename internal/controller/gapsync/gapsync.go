// Package gapsync files gap reports (Report a gap) as issues in the GitHub
// repository the admin configured, and announces each in the admin's Slack
// channel, with the platform's tokens. It runs in the controller on the
// leader only, looking for new reports every Interval, so no report is
// filed or announced twice by two replicas. Each step is done once: its
// result is stored on the report; a failure is stored too and tried again
// after retryAfter.
//
// An issue holds the report's own text and links back to the report and
// its chats in Tapas; a Slack message its kind, title and links. Neither
// holds a chat's messages, a screenshot, or the reporter's name or email:
// those stay behind Tapas's sign-in.
package gapsync

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/go-github/v93/github"
	"sigs.k8s.io/controller-runtime/pkg/log"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

const (
	// DefaultInterval is how often new reports are looked for.
	DefaultInterval = 30 * time.Second
	// fileWithin is how old a report may be and still be filed: turning
	// GitHub on does not file every report ever sent.
	fileWithin = 7 * 24 * time.Hour
	// retryAfter is how long a report whose filing failed waits.
	retryAfter = 5 * time.Minute
	// batch is the most reports filed in one pass.
	batch = 20
	// requestTimeout bounds one call to GitHub.
	requestTimeout = 30 * time.Second
	// maxError is the most of a failure's text kept on the report.
	maxError = 500
	// maxPages is the most pages read in one go: of 100 issues and of 100
	// comments when following changes, of 100 issues looking for one a lost
	// answer filed, and of 200 Slack messages looking for one.
	maxPages = 10
)

// Config wires the syncer.
type Config struct {
	Store *store.Store
	// GitHub is gapReports.github; no Repository files nothing.
	GitHub config.GapGitHubCfg
	// Slack is gapReports.slack; no Channel announces nothing. With a
	// Repository, a report is announced once filed.
	Slack config.GapSlackCfg
	// PublicURL is where people reach Tapas, for the links in an issue.
	PublicURL string
	// BrandName is branding.name, which names the platform in an issue;
	// empty is config.DefaultBrandName. Only the part before " | " is used.
	BrandName string
	// Retention is how long a report is kept once its issue is closed
	// (gapReports.retention.closedDays); zero keeps it.
	Retention time.Duration
	// Interval is how often to look; zero is DefaultInterval.
	Interval time.Duration
	// RequestTimeout bounds one call to GitHub or Slack; zero is
	// requestTimeout.
	RequestTimeout time.Duration
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// Syncer files new reports as issues. Add it to the controller's manager.
type Syncer struct {
	cfg Config
	// since is when GitHub was last read for issue changes (leader only,
	// so in memory); zero reads the last fileWithin. Reading again adds
	// nothing twice.
	since time.Time
}

// New returns the syncer.
func New(cfg Config) *Syncer {
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultInterval
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = requestTimeout
	}
	return &Syncer{cfg: cfg}
}

// NeedLeaderElection makes the manager run it on the leader only.
func (*Syncer) NeedLeaderElection() bool { return true }

// Start syncs every Interval until ctx ends (manager.Runnable).
func (s *Syncer) Start(ctx context.Context) error {
	tick := time.NewTicker(s.cfg.Interval)
	defer tick.Stop()
	for {
		if err := s.Sync(ctx); err != nil && ctx.Err() == nil {
			log.FromContext(ctx).Error(err, "filing gap reports")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// Sync files each report that waits for an issue, then announces each
// that waits for its Slack message. A report GitHub or Slack refuses
// records why and waits; an error of the database ends the pass.
func (s *Syncer) Sync(ctx context.Context) error {
	if err := s.file(ctx); err != nil {
		return err
	}
	if err := s.announce(ctx); err != nil {
		return err
	}
	if err := s.follow(ctx); err != nil {
		return err
	}
	return s.expire(ctx)
}

// expire deletes the reports whose issue was closed longer ago than
// Retention, up to batch at a pass; nothing without a Retention.
func (s *Syncer) expire(ctx context.Context) error {
	if s.cfg.Retention <= 0 {
		return nil
	}
	n, err := s.cfg.Store.GapReports().DeleteClosed(ctx, model.Actor{Person: model.SystemController}, s.cfg.Now().Add(-s.cfg.Retention), batch)
	if n > 0 {
		log.FromContext(ctx).Info("deleted gap reports closed longer than the retention", "reports", n)
	}
	return err
}

// follow reads what changed on the repository's issues since the last
// look (one page of up to 100 issues and one of comments, per pass) and
// records, on the report each was filed for, its comments, its closing or
// reopening and its labels (but the configured ones every issue gets).
func (s *Syncer) follow(ctx context.Context) error {
	g := s.cfg.GitHub
	if g.Repository == "" {
		return nil
	}
	now := s.cfg.Now()
	since := s.since
	if since.IsZero() {
		since = now.Add(-fileWithin)
	}
	client, err := s.client()
	if err != nil {
		return err
	}
	owner, repo, _ := strings.Cut(g.Repository, "/")
	// Every page, up to maxPages each: changes come oldest first, so what
	// a capped read leaves out is read from where it stopped next time.
	var issues []*github.Issue
	iopts := &github.IssueListByRepoOptions{State: "all", Sort: "updated", Direction: "asc", Since: since, ListOptions: github.ListOptions{PerPage: 100}}
	issuesDone := false
	for range maxPages {
		got, resp, err := client.Issues.ListByRepo(ctx, owner, repo, iopts)
		if err != nil {
			return fmt.Errorf("reading the issues of %s: %w", g.Repository, err)
		}
		issues = append(issues, got...)
		if resp.NextPage == 0 {
			issuesDone = true
			break
		}
		iopts.ListOptions.Page = resp.NextPage
	}
	var comments []*github.IssueComment
	co := &github.IssueListCommentsOptions{Sort: github.Ptr("updated"), Direction: github.Ptr("asc"), Since: &since, ListOptions: github.ListOptions{PerPage: 100}}
	commentsDone := false
	for range maxPages {
		got, resp, err := client.Issues.ListComments(ctx, owner, repo, 0, co)
		if err != nil {
			return fmt.Errorf("reading the issue comments of %s: %w", g.Repository, err)
		}
		comments = append(comments, got...)
		if resp.NextPage == 0 {
			commentsDone = true
			break
		}
		co.Page = resp.NextPage
	}
	byIssue := map[int64][]store.GapUpdate{}
	for _, c := range comments {
		n := issueNumber(c.GetIssueURL())
		if n == 0 {
			continue
		}
		byIssue[n] = append(byIssue[n], store.GapUpdate{
			ID: newID(), Source: fmt.Sprintf("comment:%d", c.GetID()), Kind: "comment",
			Author: c.GetUser().GetLogin(), Text: cappedText(c.GetBody()), At: c.GetCreatedAt().Time,
		})
	}
	seen := map[int64]*github.Issue{}
	for _, is := range issues {
		if !is.IsPullRequest() {
			seen[int64(is.GetNumber())] = is
		}
	}
	for n := range byIssue {
		if _, ok := seen[n]; !ok {
			seen[n] = nil
		}
	}
	for n, is := range seen {
		r, err := s.cfg.Store.GapReports().ByIssue(ctx, g.Repository, n)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		ups := byIssue[n]
		state, labels := r.IssueState, r.IssueLabels
		if is != nil {
			state, labels = is.GetState(), s.ownLabels(is.Labels)
			at := is.GetUpdatedAt().Time
			if state != r.IssueState {
				u := store.GapUpdate{ID: newID(), Source: "state:" + state + ":" + at.UTC().Format(time.RFC3339), Kind: "reopened", At: at}
				if state == "closed" {
					u.Kind, u.Text = "closed", is.GetStateReason()
				}
				ups = append(ups, u)
			}
			if !slices.Equal(labels, r.IssueLabels) {
				ups = append(ups, store.GapUpdate{ID: newID(), Source: "labels:" + strings.Join(labels, ",") + ":" + at.UTC().Format(time.RFC3339),
					Kind: "labels", Text: strings.Join(labels, ", "), At: at})
			}
		}
		if _, err := s.cfg.Store.GapReports().Record(ctx, r.ID, state, labels, ups); err != nil {
			return err
		}
	}
	// Next time from a little before now, so a change made while GitHub
	// was read is read again (recording it twice adds nothing); or, when a
	// list was cut at maxPages, from the last change it held.
	next := now.Add(-time.Minute)
	if !issuesDone && len(issues) > 0 {
		next = minTime(next, issues[len(issues)-1].GetUpdatedAt().Time)
	}
	if !commentsDone && len(comments) > 0 {
		next = minTime(next, comments[len(comments)-1].GetUpdatedAt().Time)
	}
	s.since = next
	return nil
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// ownLabels are the issue's label names, sorted, but the ones every issue
// is filed with.
func (s *Syncer) ownLabels(labels []*github.Label) []string {
	out := []string{}
	for _, l := range labels {
		if n := l.GetName(); n != "" && !slices.Contains(s.cfg.GitHub.Labels, n) {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// issueNumber is the number at the end of a comment's issue_url; 0 when
// there is none.
func issueNumber(u string) int64 {
	i := strings.LastIndex(u, "/issues/")
	if i < 0 {
		return 0
	}
	n, err := strconv.ParseInt(u[i+len("/issues/"):], 10, 64)
	if err != nil {
		return 0
	}
	return n
}

// maxUpdateText is the most of a comment kept, in characters.
const maxUpdateText = 4000

func cappedText(s string) string {
	if r := []rune(s); len(r) > maxUpdateText {
		return string(r[:maxUpdateText]) + "..."
	}
	return s
}

func newID() string { return strings.ToLower(rand.Text()) }

// file files each report that waits for an issue.
func (s *Syncer) file(ctx context.Context) error {
	g := s.cfg.GitHub
	if g.Repository == "" {
		return nil
	}
	now := s.cfg.Now()
	reports, err := s.cfg.Store.GapReports().ToFile(ctx, g.Repository, now.Add(-fileWithin), now.Add(-retryAfter), batch)
	if err != nil || len(reports) == 0 {
		return err
	}
	client, err := s.client()
	if err != nil {
		return err
	}
	owner, repo, _ := strings.Cut(g.Repository, "/")
	for _, r := range reports {
		// A report tried before may have been filed with GitHub's answer
		// lost: look for its marker before filing it again.
		var issue *github.Issue
		if !r.IssueTriedAt.IsZero() {
			issue, err = s.filed(ctx, client, owner, repo, r)
			if err != nil {
				log.FromContext(ctx).Error(err, "looking for a gap report's issue", "report", r.ID)
				if err := s.cfg.Store.GapReports().IssueFailed(ctx, r.ID, capped(err.Error()), now); err != nil {
					return err
				}
				continue
			}
		}
		if issue == nil {
			body, err := s.body(ctx, r)
			if err != nil {
				return err
			}
			// Marked tried before GitHub is called, so a pass that files
			// it and then cannot record the issue looks for it next time.
			if err := s.cfg.Store.GapReports().IssueTrying(ctx, r.ID, now); err != nil {
				return err
			}
			issue, _, err = client.Issues.Create(ctx, owner, repo, github.CreateIssueRequest{Title: defused(r.Title), Body: github.Ptr(body), Labels: g.Labels})
			if err != nil {
				log.FromContext(ctx).Error(err, "filing a gap report", "report", r.ID)
				if err := s.cfg.Store.GapReports().IssueFailed(ctx, r.ID, capped(err.Error()), now); err != nil {
					return err
				}
				continue
			}
		}
		// The UI links the address: keep only an https one.
		addr := issue.GetHTMLURL()
		if !strings.HasPrefix(addr, "https://") {
			addr = ""
		}
		if err := s.cfg.Store.GapReports().Issued(ctx, r.ID, int64(issue.GetNumber()), addr); err != nil {
			return err
		}
	}
	return nil
}

// announce posts one message in the Slack channel for each report that
// waits for it: once filed, when issues are.
func (s *Syncer) announce(ctx context.Context) error {
	sl := s.cfg.Slack
	if sl.Channel == "" {
		return nil
	}
	now := s.cfg.Now()
	reports, err := s.cfg.Store.GapReports().ToAnnounce(ctx, now.Add(-fileWithin), now.Add(-retryAfter), s.cfg.GitHub.Repository != "", batch)
	if err != nil || len(reports) == 0 {
		return err
	}
	b, err := os.ReadFile(sl.BotTokenFile)
	if err != nil {
		// The path is config; the error never holds the token.
		return fmt.Errorf("gapReports.slack.botTokenFile: %w", err)
	}
	token := strings.TrimSpace(string(b))
	for _, r := range reports {
		// A report tried before may have been posted with Slack's answer
		// lost: read the channel for its message before posting again.
		if !r.SlackTriedAt.IsZero() {
			found, err := s.slackPosted(ctx, token, r)
			if err != nil {
				log.FromContext(ctx).Error(err, "reading the Slack channel for a gap report", "report", r.ID)
				if err := s.cfg.Store.GapReports().AnnounceFailed(ctx, r.ID, capped(err.Error()), now); err != nil {
					return err
				}
				continue
			}
			if found {
				if err := s.cfg.Store.GapReports().Announced(ctx, r.ID, now); err != nil {
					return err
				}
				continue
			}
		}
		// Marked tried before Slack is called, so a pass that posts it and
		// then cannot record that reads the channel next time.
		if err := s.cfg.Store.GapReports().AnnounceTrying(ctx, r.ID, now); err != nil {
			return err
		}
		err := s.postSlack(ctx, token, s.message(r))
		if err != nil {
			log.FromContext(ctx).Error(err, "announcing a gap report", "report", r.ID)
			if err := s.cfg.Store.GapReports().AnnounceFailed(ctx, r.ID, capped(err.Error()), now); err != nil {
				return err
			}
			continue
		}
		if err := s.cfg.Store.GapReports().Announced(ctx, r.ID, now); err != nil {
			return err
		}
	}
	return nil
}

// postSlack posts text in the channel with chat.postMessage, unfurling
// off, within RequestTimeout. Slack's own refusal ({"ok": false}) and a
// rate limit are errors, tried again at a later pass; no error holds the
// token.
func (s *Syncer) postSlack(ctx context.Context, token, text string) error {
	api := s.cfg.Slack.APIURL
	if api == "" {
		api = "https://slack.com/api/"
	}
	body, err := json.Marshal(map[string]any{"channel": s.cfg.Slack.Channel, "text": text, "unfurl_links": false, "unfurl_media": false})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(api, "/")+"/chat.postMessage", bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("gapReports.slack.apiURL: %w", err)
	}
	req.Header.Set("Content-Type", "application/json; charset=utf-8")
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("posting to Slack: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("posting to Slack: HTTP %d", resp.StatusCode)
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&out); err != nil {
		return fmt.Errorf("posting to Slack: %w", err)
	}
	if !out.OK {
		return fmt.Errorf("posting to Slack: %s", out.Error)
	}
	return nil
}

// slackPosted reports whether the channel holds a message linking r's
// page in Tapas, among those posted since r was created (at most maxPages
// pages of 200), with conversations.history. It needs the bot to read the
// channel (channels:history, or groups:history for a private one); an
// error says so, and nothing is posted then.
func (s *Syncer) slackPosted(ctx context.Context, token string, r store.GapReport) (bool, error) {
	api := s.cfg.Slack.APIURL
	if api == "" {
		api = "https://slack.com/api/"
	}
	link := s.reportURL(r)
	cursor := ""
	for range maxPages {
		q := url.Values{"channel": {s.cfg.Slack.Channel}, "oldest": {strconv.FormatInt(r.CreatedAt.Add(-time.Minute).Unix(), 10)}, "limit": {"200"}}
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		var out struct {
			OK       bool   `json:"ok"`
			Error    string `json:"error"`
			Messages []struct {
				Text string `json:"text"`
			} `json:"messages"`
			Meta struct {
				NextCursor string `json:"next_cursor"`
			} `json:"response_metadata"`
		}
		if err := s.slackGet(ctx, token, strings.TrimSuffix(api, "/")+"/conversations.history?"+q.Encode(), &out); err != nil {
			return false, fmt.Errorf("reading the Slack channel to check for an earlier message (the bot needs channels:history, or groups:history in a private channel): %w", err)
		}
		if !out.OK {
			return false, fmt.Errorf("reading the Slack channel to check for an earlier message (the bot needs channels:history, or groups:history in a private channel): %s", out.Error)
		}
		for _, m := range out.Messages {
			if strings.Contains(m.Text, "<"+link+"|") || strings.Contains(m.Text, "<"+link+">") {
				return true, nil
			}
		}
		if cursor = out.Meta.NextCursor; cursor == "" {
			break
		}
	}
	return false, nil
}

// slackGet reads a Slack Web API address into out, within RequestTimeout.
func (s *Syncer) slackGet(ctx context.Context, token, addr string, out any) error {
	ctx, cancel := context.WithTimeout(ctx, s.cfg.RequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return fmt.Errorf("gapReports.slack.apiURL: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(out)
}

// reportURL is report r's page in Tapas.
func (s *Syncer) reportURL(r store.GapReport) string {
	return strings.TrimSuffix(s.cfg.PublicURL, "/") + "/reports/" + r.ID
}

// slackText makes a reporter's text plain in a Slack message: no markup,
// so no link and no <!channel>.
var slackText = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace

// message is a report's Slack text: its kind and title, its issue when
// filed, and the report, named by the platform's brand.
func (s *Syncer) message(r store.GapReport) string {
	report := s.reportURL(r)
	title := slackText(r.Title)
	if r.IssueURL != "" {
		return fmt.Sprintf("New %s: <%s|%s> (issue #%d). <%s|Open the report in %s>", strings.ToLower(kindNames[r.Kind]), r.IssueURL, title, r.IssueNumber, report, slackText(s.brand()))
	}
	return fmt.Sprintf("New %s: <%s|%s>", strings.ToLower(kindNames[r.Kind]), report, title)
}

// marker is the hidden line at the end of a report's issue that names
// the report, so a later try finds the issue it filed.
func marker(id string) string { return "<!-- report-a-gap:" + id + " -->" }

// filed is the issue of the repository whose body holds r's marker, from
// those updated since r was created (pull requests aside); nil when there
// is none. It reads at most maxPages pages of 100.
func (s *Syncer) filed(ctx context.Context, client *github.Client, owner, repo string, r store.GapReport) (*github.Issue, error) {
	opts := &github.IssueListByRepoOptions{State: "all", Sort: "created", Direction: "asc", Since: r.CreatedAt.Add(-time.Minute), ListOptions: github.ListOptions{PerPage: 100}}
	mark := marker(r.ID)
	for range maxPages {
		got, resp, err := client.Issues.ListByRepo(ctx, owner, repo, opts)
		if err != nil {
			return nil, fmt.Errorf("looking for the issue of report %s: %w", r.ID, err)
		}
		for _, is := range got {
			if !is.IsPullRequest() && strings.Contains(is.GetBody(), mark) {
				return is, nil
			}
		}
		if resp.NextPage == 0 {
			break
		}
		opts.ListOptions.Page = resp.NextPage
	}
	return nil, nil
}

// brand is the platform's name in an issue: branding.name's part before
// " | ", as the UI's sidebar shows it.
func (s *Syncer) brand() string {
	name := s.cfg.BrandName
	if name == "" {
		name = config.DefaultBrandName
	}
	if short, _, _ := strings.Cut(name, " | "); strings.TrimSpace(short) != "" {
		return strings.TrimSpace(short)
	}
	return name
}

// client is a GitHub client with the token read from its file now, so a
// rotated token is used at the next pass.
func (s *Syncer) client() (*github.Client, error) {
	b, err := os.ReadFile(s.cfg.GitHub.TokenFile)
	if err != nil {
		// The path is config; the error never holds the token.
		return nil, fmt.Errorf("gapReports.github.tokenFile: %w", err)
	}
	opts := []github.ClientOptionsFunc{github.WithTimeout(s.cfg.RequestTimeout), github.WithAuthToken(strings.TrimSpace(string(b)))}
	if u := s.cfg.GitHub.APIURL; u != "" {
		opts = append(opts, github.WithURLs(&u, nil))
	}
	client, err := github.NewClient(opts...)
	if err != nil {
		return nil, fmt.Errorf("gapReports.github: %w", err)
	}
	return client, nil
}

// headings are each kind's fields with their heading in an issue.
var headings = map[string][][2]string{
	"bug":     {{"happened", "What happened"}, {"expected", "What was expected"}, {"steps", "Steps to reproduce"}},
	"feature": {{"problem", "The problem"}, {"solution", "Proposed solution"}, {"context", "More context"}},
}

var kindNames = map[string]string{"bug": "Bug report", "feature": "Feature request"}

// body is the issue's text: the report's fields under headings, then
// links back to it and its chats.
func (s *Syncer) body(ctx context.Context, r store.GapReport) (string, error) {
	files, err := s.cfg.Store.GapReports().Files(ctx, r.ID)
	if err != nil {
		return "", err
	}
	chats, err := s.cfg.Store.GapReports().Chats(ctx, r.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s** sent with Report a gap.\n", kindNames[r.Kind])
	for _, h := range headings[r.Kind] {
		if v := r.Details[h[0]]; v != "" {
			fmt.Fprintf(&b, "\n### %s\n\n%s\n", h[1], defused(v))
		}
	}
	link := strings.TrimSuffix(s.cfg.PublicURL, "/") + "/reports/" + r.ID
	fmt.Fprintf(&b, "\n### In %s\n\n", s.brand())
	fmt.Fprintf(&b, "- [The report](%s)", link)
	if n := len(files); n > 0 {
		fmt.Fprintf(&b, ", with %d %s", n, plural(n, "screenshot", "screenshots"))
	}
	b.WriteString("\n")
	// Chats by number only: a chat's title is the start of a private
	// message, which stays in Tapas.
	for i, c := range chats {
		fmt.Fprintf(&b, "- [Chat %d](%s/chats/%s), %d %s\n", i+1, link, c.ID, c.Count, plural(int(c.Count), "message", "messages"))
	}
	b.WriteString("\nThe report and what is attached open for the reporter, platform admins and the reviewers, signed in.\n")
	b.WriteString("\n" + marker(r.ID) + "\n")
	return b.String(), nil
}

var (
	// mention is an at sign that starts a word: @someone, @org/team.
	mention = regexp.MustCompile(`@(\w)`)
	// crossRef is a reference to another repository's issue: org/repo#12.
	crossRef = regexp.MustCompile(`([\w.-]+/[\w.-]+)#(\d)`)
)

// defused is a reporter's text with a zero-width space after each
// mention's at sign and each cross-repository reference's hash, so GitHub
// neither notifies anyone the reporter named nor marks another issue as
// mentioned, in the platform account's name.
func defused(s string) string {
	return crossRef.ReplaceAllString(mention.ReplaceAllString(s, "@​$1"), "$1#​$2")
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func capped(s string) string {
	if len(s) > maxError {
		return s[:maxError]
	}
	return s
}
