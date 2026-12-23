// Package gaps serves "Report a gap": a person reports a bug or asks for a
// feature from inside Tapas, with screenshots, and reads back the reports
// they sent. A report is read by its reporter and, in the browser only, by
// platform admins and the reviewer groups (the team that works on it); each
// read by someone else is audited. Each person lists only their own.
package gaps

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/ratelimit"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
	"github.com/nebari-dev/javo/internal/thumbnail"
)

// Route is where the report routes live.
const Route = "/api/gaps"

// The kinds of report.
const (
	KindBug     = "bug"
	KindFeature = "feature"
)

const (
	// MaxTitle is the most characters a report's title may have.
	MaxTitle = 200
	// MaxText is the most characters any other field may have.
	MaxText = 10000
	// PerDay is the most reports one person may send in 24 hours.
	PerDay = 20
	// MaxFiles is the most pictures one report may have, and the most that
	// may wait for one person's next report.
	MaxFiles = 5
	// MaxFileBytes caps one uploaded picture; MaxFileSide is the longest
	// side it is kept at.
	MaxFileBytes = 8 << 20
	MaxFileSide  = 2560
	// fileWait is how long an uploaded picture waits for a report before
	// the next upload drops it.
	fileWait = 24 * time.Hour
	// maxFileName is the most bytes of a picture's name that are kept.
	maxFileName = 200
	// MaxChats is the most chats one report may have; maxChatBytes caps the
	// copy of one, as JSON.
	MaxChats     = 3
	maxChatBytes = 1 << 20
)

// field is one text field of a kind of report.
type field struct {
	name     string
	required bool
	get      func(*GapReport) string
}

// fields are each kind's text fields; a field of another kind is refused.
var fields = map[string][]field{
	KindBug: {
		{"happened", true, func(r *GapReport) string { return r.Happened }},
		{"expected", true, func(r *GapReport) string { return r.Expected }},
		{"steps", false, func(r *GapReport) string { return r.Steps }},
	},
	KindFeature: {
		{"problem", true, func(r *GapReport) string { return r.Problem }},
		{"solution", false, func(r *GapReport) string { return r.Solution }},
		{"context", false, func(r *GapReport) string { return r.Context }},
	},
}

// API serves the report routes.
type API struct {
	DB *store.Store
	// Off is gapReports.enabled false: the status says so and every other
	// route answers 404.
	Off bool
	// Reviewers are the groups who read every report (gapReports.reviewers);
	// Roles say who is a platform admin, who also does.
	Reviewers config.RoleBinding
	Roles     config.Roles
	// Repository is where reports are filed as issues (owner/name), told
	// to the person on the form; empty files none.
	Repository string
	// People names a report's reporter to whoever reads it. Nil names no one.
	People interface {
		ByName(ctx context.Context, name string) (model.Person, error)
	}
	// Decodes bounds how many uploaded pictures are decoded at once.
	Decodes *ratelimit.Concurrent
	// Chats reads the caller's own conversations, to copy the chosen
	// messages into a report; *chat.API satisfies it.
	Chats interface {
		History(ctx context.Context, id string) (chat.ChatHistory, error)
	}
	// Now is the clock; nil is time.Now.
	Now func() time.Time
}

// GapStatus is whether people may report gaps here.
type GapStatus struct {
	Enabled bool `json:"enabled" doc:"Report a gap is on"`
	// Repository is where reports become GitHub issues; absent when none.
	Repository string `json:"repository,omitempty" doc:"The GitHub repository (owner/name) reports are filed in as issues; the issue holds what you write in the form"`
	// Reviewer is true when the caller reads every report (GET /api/gaps?all=true).
	Reviewer bool `json:"reviewer,omitempty" doc:"You read every report: the team that works on them, or a platform admin"`
}

// GapIssue is the GitHub issue a report was filed as.
type GapIssue struct {
	Number int64  `json:"number"`
	URL    string `json:"url"`
	State  string `json:"state" doc:"open or closed, as last seen"`
}

// GapUpdate is something that happened on a report's issue.
type GapUpdate struct {
	Kind   string    `json:"kind" doc:"comment, closed, reopened or labels"`
	Author string    `json:"author,omitempty" doc:"Who wrote a comment, by their GitHub login"`
	Text   string    `json:"text,omitempty" doc:"A comment's text, why it was closed (completed, not_planned), or the labels now"`
	At     time.Time `json:"at"`
	Seen   bool      `json:"seen" doc:"The reporter opened the report since"`
}

// GapUnseen is a report of the caller's with updates they have not seen.
type GapUnseen struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Updates int    `json:"updates"`
}

// GapReport is what a person sends: a bug (happened, expected, steps) or a
// feature request (problem, solution, context).
type GapReport struct {
	Kind     string `json:"kind" doc:"bug or feature"`
	Title    string `json:"title" doc:"One line, at most 200 characters"`
	Happened string `json:"happened,omitempty" doc:"Bug: what happened (required)"`
	Expected string `json:"expected,omitempty" doc:"Bug: what you expected (required)"`
	Steps    string `json:"steps,omitempty" doc:"Bug: the steps that make it happen"`
	Problem  string `json:"problem,omitempty" doc:"Feature: the problem it solves (required)"`
	Solution string `json:"solution,omitempty" doc:"Feature: the solution you propose"`
	Context  string `json:"context,omitempty" doc:"Feature: anything else that helps"`
	// Files are pictures the caller uploaded for this report.
	Files []string `json:"files,omitempty" maxItems:"5" doc:"Ids of pictures you uploaded with PUT /api/gaps/files"`
	// Chats are the caller's own conversations, or messages of them, to
	// copy into the report.
	Chats []GapChatPick `json:"chats,omitempty" doc:"Conversations of yours to attach, at most 3"`
}

// GapChatPick is one of the caller's conversations to attach: all of its
// messages, or the ones named.
type GapChatPick struct {
	Conversation string   `json:"conversation" doc:"The conversation's id"`
	Title        string   `json:"title" doc:"What to call it in the report, at most 200 characters"`
	Messages     []string `json:"messages,omitempty" maxItems:"500" doc:"The ids of the messages to attach; none attaches them all"`
	// Tools keeps what the assistant's tools were given and gave back;
	// without it a tool call is named only.
	Tools bool `json:"tools,omitempty" doc:"Also attach what each tool was given and gave back (commands, file contents, connector answers)"`
}

// GapChatSummary is a chat attached to a report.
type GapChatSummary struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Messages int64  `json:"messages" doc:"How many messages were attached"`
}

// GapChatView is a chat attached to a report: the messages as they were
// when it was sent.
type GapChatView struct {
	ID       string             `json:"id"`
	Title    string             `json:"title"`
	Messages []chat.ChatMessage `json:"messages"`
}

type chatInput struct {
	ID   string `path:"id" doc:"The report's id"`
	Chat string `path:"chat" doc:"The chat's id"`
}

// GapFileView is a picture attached to a report.
type GapFileView struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	ContentType string `json:"contentType" doc:"image/png or image/jpeg"`
	Size        int64  `json:"size" doc:"Bytes"`
}

// GapPerson names a report's reporter.
type GapPerson struct {
	Username    string `json:"username"`
	DisplayName string `json:"displayName,omitempty"`
	Email       string `json:"email,omitempty"`
}

// GapReportView is a stored report as its reporter reads it.
type GapReportView struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind" doc:"bug or feature"`
	Title     string    `json:"title"`
	Happened  string    `json:"happened,omitempty"`
	Expected  string    `json:"expected,omitempty"`
	Steps     string    `json:"steps,omitempty"`
	Problem   string    `json:"problem,omitempty"`
	Solution  string    `json:"solution,omitempty"`
	Context   string    `json:"context,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	// Issue is the GitHub issue it was filed as; absent until then.
	Issue *GapIssue `json:"issue,omitempty"`
	// Updates, Files, Chats and Reporter are on one report's answer, not in
	// a list.
	Updates  []GapUpdate      `json:"updates,omitempty"`
	Files    []GapFileView    `json:"files,omitempty"`
	Chats    []GapChatSummary `json:"chats,omitempty"`
	Reporter *GapPerson       `json:"reporter,omitempty"`
}

type fileInput struct {
	ID   string `path:"id" doc:"The report's id"`
	File string `path:"file" doc:"The picture's id"`
}

type uploadInput struct {
	Name    string `query:"name" maxLength:"255" doc:"The picture's file name, for display"`
	RawBody []byte `contentType:"image/png" doc:"A PNG or JPEG image, at most 8 MB and 16 megapixels"`
}

type idInput struct {
	ID string `path:"id" doc:"The report's id"`
}

// Register adds the report routes.
func (a *API) Register(api huma.API) {
	tagged := func(op huma.Operation) huma.Operation {
		op.Tags = []string{"gaps"}
		op.Errors = append(op.Errors, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound)
		return op
	}

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapStatus", Method: http.MethodGet, Path: Route + "/status",
		Summary: "Whether you may report a gap here",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body GapStatus }, error) {
		if err := noAppTokens(ctx); err != nil {
			return nil, err
		}
		st := GapStatus{Enabled: !a.Off}
		if st.Enabled {
			st.Repository = a.Repository
			st.Reviewer = a.reviewer(authn.User(ctx))
		}
		return &struct{ Body GapStatus }{st}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "createGapReport", Method: http.MethodPost, Path: Route,
		Summary: "Report a bug or ask for a feature (browser session only)",
		Description: "A bug needs happened and expected; a feature request needs problem. A field of the other " +
			"kind is refused. 429 after 20 reports in 24 hours. 404 while Report a gap is off.",
		DefaultStatus: http.StatusCreated,
		Security:      authn.SessionOnly,
		Errors:        []int{http.StatusUnprocessableEntity, http.StatusTooManyRequests},
	}), func(ctx context.Context, in *struct{ Body GapReport }) (*struct{ Body GapReportView }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgGapReportSessionOnly))
		}
		return a.file(ctx, in.Body)
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "listGapReports", Method: http.MethodGet, Path: Route,
		Summary:     "The reports you sent, newest first; with all, every report (reviewers and platform admins)",
		Description: "all lists every report, newest first, at most " + strconv.Itoa(MaxListAll) + ", each with who sent it; it is recorded in the audit log. 403 for anyone who does not read every report.",
	}), func(ctx context.Context, in *struct {
		All bool `query:"all" doc:"Every report, for the team that works on them"`
	}) (*struct{ Body []GapReportView }, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		if in.All {
			return a.listAll(ctx)
		}
		rows, err := a.DB.GapReports().ListByReporter(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("gap_report.list_failed", err)
		}
		out := &struct{ Body []GapReportView }{Body: make([]GapReportView, 0, len(rows))}
		for _, r := range rows {
			out.Body = append(out.Body, viewOf(r))
		}
		return out, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "listUnseenGapUpdates", Method: http.MethodGet, Path: Route + "/unseen",
		Summary: "Your reports whose issue has updates you have not seen",
	}), func(ctx context.Context, _ *struct{}) (*struct{ Body []GapUnseen }, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		rows, err := a.DB.GapReports().Unseen(ctx, authn.User(ctx).ID)
		if err != nil {
			return nil, problem.Internal("gap_report.unseen_failed", err)
		}
		out := &struct{ Body []GapUnseen }{Body: make([]GapUnseen, 0, len(rows))}
		for _, r := range rows {
			out.Body = append(out.Body, GapUnseen{ID: r.ReportID, Title: r.Title, Updates: r.Count})
		}
		return out, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "markGapReportSeen", Method: http.MethodPost, Path: Route + "/{id}/seen",
		Summary:       "Mark the updates on one of your reports as seen",
		Description:   "Only the reporter marks them; anyone else is told the report does not exist.",
		DefaultStatus: http.StatusNoContent,
	}), func(ctx context.Context, in *idInput) (*struct{}, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		r, err := a.DB.GapReports().Get(ctx, in.ID)
		switch {
		case errors.Is(err, store.ErrNotFound) || (err == nil && r.Reporter != authn.User(ctx).ID):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapReportNotFound))
		case err != nil:
			return nil, problem.Internal("gap_report.get_failed", err)
		}
		if err := a.DB.GapReports().MarkSeen(ctx, r.ID, a.now()); err != nil {
			return nil, problem.Internal("gap_report.seen_failed", err)
		}
		return nil, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapReport", Method: http.MethodGet, Path: Route + "/{id}",
		Summary:     "One report you sent",
		Description: "Another person's report is a 404, the same as one that does not exist.",
	}), func(ctx context.Context, in *idInput) (*struct{ Body GapReportView }, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		r, err := a.readable(ctx, in.ID, nil)
		if err != nil {
			return nil, err
		}
		return a.full(ctx, r)
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "uploadGapFile", Method: http.MethodPut, Path: Route + "/files",
		Summary: "Upload a picture for the report you are about to send (browser session only)",
		Description: "The image is checked by its bytes, decoded and encoded again, and shrunk to at most " +
			"2560 pixels on its longest side. It waits for your next report (its files) for a day; at most 5 wait at once.",
		DefaultStatus: http.StatusCreated,
		Security:      authn.SessionOnly,
		Errors:        []int{http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusServiceUnavailable},
		MaxBodyBytes:  MaxFileBytes,
	}), func(ctx context.Context, in *uploadInput) (*struct{ Body GapFileView }, error) {
		if authn.NoTokens(ctx) != nil {
			return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgGapReportSessionOnly))
		}
		if a.Off {
			return nil, off()
		}
		// Checked again when it is stored; here so a person at the cap does
		// not spend the decode places everyone shares.
		owner := authn.User(ctx).ID
		switch n, err := a.DB.GapReports().Waiting(ctx, owner, a.now().Add(-fileWait)); {
		case err != nil:
			return nil, problem.Internal("gap_report.waiting_failed", err)
		case n >= MaxFiles:
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgGapFilesWaiting, MaxFiles))
		}
		release, ok := a.Decodes.Acquire("")
		if !ok {
			return nil, problem.New(http.StatusServiceUnavailable, reasons.Msg(reasons.MsgThumbnailBusy)).WithHeader("Retry-After", "2")
		}
		data, typ, err := thumbnail.Reencode(in.RawBody, MaxFileBytes, MaxFileSide)
		release()
		switch {
		case errors.Is(err, thumbnail.ErrTooLarge):
			return nil, problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgGapFileTooLarge))
		case errors.Is(err, thumbnail.ErrUnsupported):
			return nil, problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgThumbnailNotImage))
		case err != nil:
			return nil, problem.Internal("gap_report.encode_failed", err)
		}
		now := a.now().Truncate(time.Millisecond)
		f := store.GapFile{ID: strings.ToLower(rand.Text()), Owner: owner, Name: fileName(in.Name), ContentType: typ, Data: data, CreatedAt: now}
		switch err := a.DB.GapReports().AddFile(ctx, f, MaxFiles, now.Add(-fileWait)); {
		case errors.Is(err, store.ErrLimit):
			return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgGapFilesWaiting, MaxFiles))
		case err != nil:
			return nil, problem.Internal("gap_report.upload_failed", err)
		}
		return &struct{ Body GapFileView }{GapFileView{ID: f.ID, Name: f.Name, ContentType: typ, Size: int64(len(data))}}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapFile", Method: http.MethodGet, Path: Route + "/{id}/files/{file}",
		Summary: "A picture of a report, for whoever may read the report",
		Responses: map[string]*huma.Response{"200": {
			Description: "The picture",
			Content: map[string]*huma.MediaType{
				"image/png":  {Schema: &huma.Schema{Type: "string", Format: "binary"}},
				"image/jpeg": {Schema: &huma.Schema{Type: "string", Format: "binary"}},
			},
		}},
	}), func(ctx context.Context, in *fileInput) (*huma.StreamResponse, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		if _, err := a.readable(ctx, in.ID, map[string]string{"file": in.File}); err != nil {
			return nil, err
		}
		f, err := a.DB.GapReports().File(ctx, in.ID, in.File)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapFileNotFound))
		case err != nil:
			return nil, problem.Internal("gap_report.file_failed", err)
		}
		return &huma.StreamResponse{Body: func(hc huma.Context) {
			// Always a PNG or JPEG the gateway encoded; the headers keep a
			// browser from reading it as anything else.
			hc.SetHeader("Content-Type", f.ContentType)
			hc.SetHeader("X-Content-Type-Options", "nosniff")
			hc.SetHeader("Content-Disposition", "inline")
			hc.SetHeader("Content-Security-Policy", fileSandbox)
			hc.SetHeader("Cross-Origin-Resource-Policy", "same-origin")
			hc.SetHeader("Cache-Control", "private, no-store")
			hc.SetHeader("Content-Length", strconv.Itoa(len(f.Data)))
			hc.SetStatus(http.StatusOK)
			_, _ = hc.BodyWriter().Write(f.Data)
		}}, nil
	})

	huma.Register(api, tagged(huma.Operation{
		OperationID: "getGapChat", Method: http.MethodGet, Path: Route + "/{id}/chats/{chat}",
		Summary: "A chat attached to a report, as it was sent, for whoever may read the report",
	}), func(ctx context.Context, in *chatInput) (*struct{ Body GapChatView }, error) {
		if err := a.open(ctx); err != nil {
			return nil, err
		}
		if _, err := a.readable(ctx, in.ID, map[string]string{"chat": in.Chat}); err != nil {
			return nil, err
		}
		c, err := a.DB.GapReports().Chat(ctx, in.ID, in.Chat)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapChatNotFound))
		case err != nil:
			return nil, problem.Internal("gap_report.chat_failed", err)
		}
		out := GapChatView{ID: c.ID, Title: c.Title}
		if err := json.Unmarshal(c.Messages, &out.Messages); err != nil {
			return nil, problem.Internal("gap_report.chat_decode_failed", err)
		}
		return &struct{ Body GapChatView }{out}, nil
	})
}

// copyChats reads each picked conversation from the caller's own chat app
// and keeps the messages chosen (all when none are), as the chat API
// answers them, without the address of any file a message lists: that
// address reads whoever opens it's own home. A pick that cannot be copied
// is 422 on body.chats; the chat app's own refusals (not running, chat
// off) pass on as they are.

// MaxListAll is the most reports one list of every report holds.
const MaxListAll = 500

// listAll is every report, newest first, each with who sent it, for a
// reviewer or a platform admin; the list is recorded in the audit log.
func (a *API) listAll(ctx context.Context) (*struct{ Body []GapReportView }, error) {
	if !a.reviewer(authn.User(ctx)) {
		return nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgGapListAllReviewersOnly))
	}
	rows, err := a.DB.GapReports().ListAll(ctx, MaxListAll)
	if err != nil {
		return nil, problem.Internal("gap_report.list_failed", err)
	}
	if err := a.DB.GapReports().AuditListAll(ctx, authn.Actor(ctx), len(rows)); err != nil {
		return nil, problem.Internal("gap_report.audit_failed", err)
	}
	out := &struct{ Body []GapReportView }{Body: make([]GapReportView, 0, len(rows))}
	for _, r := range rows {
		v := viewOf(r)
		// Who sent it, by their account name when the directory has no entry.
		v.Reporter = &GapPerson{Username: r.Reporter}
		if a.People != nil {
			if p, err := a.People.ByName(ctx, r.Reporter); err == nil {
				v.Reporter = &GapPerson{Username: p.Username, DisplayName: p.DisplayName}
			}
		}
		out.Body = append(out.Body, v)
	}
	return out, nil
}

// file stores report as the caller's: the form's route and an approved
// report-gap plan both file through here, with the same checks and limits.
func (a *API) file(ctx context.Context, report GapReport) (*struct{ Body GapReportView }, error) {
	if a.Off {
		return nil, off()
	}
	r, err := check(report)
	if err != nil {
		return nil, err
	}
	if len(r.Files) > MaxFiles {
		return nil, problem.FieldError("files", reasons.MsgGapFilesTooMany, MaxFiles)
	}
	now := a.now().Truncate(time.Millisecond)
	// Checked again when it is stored; here so a person at the cap does
	// not make the gateway read their chats.
	switch n, err := a.DB.GapReports().Recent(ctx, authn.User(ctx).ID, now.Add(-24*time.Hour)); {
	case err != nil:
		return nil, problem.Internal("gap_report.count_failed", err)
	case n >= PerDay:
		return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgGapReportTooMany, PerDay))
	}
	chats, err := a.copyChats(ctx, r.Chats)
	if err != nil {
		return nil, err
	}
	// The store keeps milliseconds (now, above): the answer says what a
	// read gives back.
	// Filed only in the repository this form named, if any.
	row := store.GapReport{ID: strings.ToLower(rand.Text()), Reporter: authn.User(ctx).ID, Kind: r.Kind, Title: r.Title, Repository: a.Repository,
		Details: detailsOf(&r), CreatedAt: now}
	switch err := a.DB.GapReports().Create(ctx, authn.Actor(ctx), row, PerDay, now.Add(-24*time.Hour), store.GapAttachments{Files: r.Files, Chats: chats}); {
	case errors.Is(err, store.ErrLimit):
		return nil, problem.New(http.StatusTooManyRequests, reasons.Msg(reasons.MsgGapReportTooMany, PerDay))
	case errors.Is(err, store.ErrNotFound):
		return nil, problem.FieldError("files", reasons.MsgGapFileUnknown)
	case err != nil:
		return nil, problem.Internal("gap_report.create_failed", err)
	}
	return a.full(ctx, row)
}

func (a *API) copyChats(ctx context.Context, picks []GapChatPick) ([]store.GapChat, error) {
	if len(picks) > MaxChats {
		return nil, problem.FieldError("chats", reasons.MsgGapChatsTooMany, MaxChats)
	}
	out := make([]store.GapChat, 0, len(picks))
	for _, p := range picks {
		title := strings.TrimSpace(p.Title)
		if title == "" || utf8.RuneCountInString(title) > MaxTitle {
			return nil, problem.FieldError("chats", reasons.MsgGapTitleInvalid, MaxTitle)
		}
		if a.Chats == nil {
			return nil, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgChatOff))
		}
		h, err := a.Chats.History(ctx, p.Conversation)
		if err != nil {
			return nil, err
		}
		msgs, ok := chosen(h.Messages, p.Messages, p.Tools)
		if !ok {
			return nil, problem.FieldError("chats", reasons.MsgGapChatMessageGone)
		}
		raw, err := json.Marshal(msgs)
		if err != nil {
			return nil, problem.Internal("gap_report.chat_encode_failed", err)
		}
		if len(raw) > maxChatBytes {
			return nil, problem.FieldError("chats", reasons.MsgGapChatTooLarge, maxChatBytes>>20)
		}
		out = append(out, store.GapChat{ID: strings.ToLower(rand.Text()), Conversation: p.Conversation, Title: title, Messages: raw, Count: int64(len(msgs))})
	}
	return out, nil
}

// chosen is the messages named by ids (all when ids is empty), in the
// conversation's order, false when an id is not among them. Each keeps its
// text, notes, files (named, their url removed) and tool calls (named, and
// with what they were given and gave back only with tools); never the
// model's reasoning.
func chosen(all []chat.ChatMessage, ids []string, tools bool) ([]chat.ChatMessage, bool) {
	want := map[string]bool{}
	for _, id := range ids {
		want[id] = true
	}
	out := []chat.ChatMessage{}
	for _, m := range all {
		if len(ids) > 0 && !want[m.ID] {
			continue
		}
		delete(want, m.ID)
		parts := make([]map[string]any, 0, len(m.Parts))
		for _, p := range m.Parts {
			switch p["type"] {
			case "reasoning", "step-start":
				continue
			case "file":
				p = maps.Clone(p)
				delete(p, "url")
			case "dynamic-tool":
				if !tools {
					p = map[string]any{"type": p["type"], "toolName": p["toolName"], "state": p["state"]}
				}
			}
			parts = append(parts, p)
		}
		m.Parts = parts
		out = append(out, m)
	}
	return out, len(want) == 0
}

// fileSandbox lets a picture be nothing but an image.
const fileSandbox = "default-src 'none'; img-src 'self'; sandbox"

// readable is report id when the caller may read it: its reporter, or, in
// a browser session, a platform admin or a member of a reviewer group,
// whose read is audited (what names the attachment read, if any). Anyone else
// is told it does not exist. Without its audit row nobody else reads it.
func (a *API) readable(ctx context.Context, id string, what map[string]string) (store.GapReport, error) {
	notFound := problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapReportNotFound))
	r, err := a.DB.GapReports().Get(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return r, notFound
	case err != nil:
		return r, problem.Internal("gap_report.get_failed", err)
	}
	p := authn.User(ctx)
	if r.Reporter == p.ID {
		return r, nil
	}
	if authn.NoTokens(ctx) != nil || !a.reviewer(p) {
		return r, notFound
	}
	if err := a.DB.GapReports().AuditRead(ctx, authn.Actor(ctx), r, what); err != nil {
		return r, problem.Internal("gap_report.audit_failed", err)
	}
	return r, nil
}

// reviewer is a platform admin or a member of a reviewer group.
func (a *API) reviewer(p authz.Principal) bool {
	if slices.Contains(authz.RolesOf(p, a.Roles), authz.RolePlatformAdmin) {
		return true
	}
	return !p.MemberOnly && slices.ContainsFunc(p.Groups, func(g string) bool { return slices.Contains(a.Reviewers.Groups, g) })
}

// full is r with its pictures and its reporter, as one report's answer.
func (a *API) full(ctx context.Context, r store.GapReport) (*struct{ Body GapReportView }, error) {
	v := viewOf(r)
	files, err := a.DB.GapReports().Files(ctx, r.ID)
	if err != nil {
		return nil, problem.Internal("gap_report.files_failed", err)
	}
	v.Files = make([]GapFileView, 0, len(files))
	for _, f := range files {
		v.Files = append(v.Files, GapFileView{ID: f.ID, Name: f.Name, ContentType: f.ContentType, Size: f.Size})
	}
	chats, err := a.DB.GapReports().Chats(ctx, r.ID)
	if err != nil {
		return nil, problem.Internal("gap_report.chats_failed", err)
	}
	ups, err := a.DB.GapReports().Updates(ctx, r.ID)
	if err != nil {
		return nil, problem.Internal("gap_report.updates_failed", err)
	}
	v.Updates = make([]GapUpdate, 0, len(ups))
	for _, u := range ups {
		v.Updates = append(v.Updates, GapUpdate{Kind: u.Kind, Author: u.Author, Text: u.Text, At: u.At, Seen: u.Seen})
	}
	v.Chats = make([]GapChatSummary, 0, len(chats))
	for _, c := range chats {
		v.Chats = append(v.Chats, GapChatSummary{ID: c.ID, Title: c.Title, Messages: c.Count})
	}
	if a.People != nil {
		if p, err := a.People.ByName(ctx, r.Reporter); err == nil {
			v.Reporter = &GapPerson{Username: p.Username, DisplayName: p.DisplayName, Email: p.Email}
		}
	}
	return &struct{ Body GapReportView }{v}, nil
}

// fileName is the last part of name, without control or formatting
// characters, at most maxFileName bytes; "screenshot" when nothing is left.
func fileName(name string) string {
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	for len(name) > maxFileName {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name == "" {
		return "screenshot"
	}
	return name
}

func (a *API) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
}

// noAppTokens refuses every app's and job's token, a trusted agent's
// included, as the chat API does: a report holds copies of chats.
func noAppTokens(ctx context.Context) error {
	if authn.ViaAppToken(ctx) {
		return problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgGapNotForAppTokens))
	}
	return nil
}

// open refuses what every route but the status refuses: an app's or job's
// token, and any request while Report a gap is off.
func (a *API) open(ctx context.Context) error {
	if err := noAppTokens(ctx); err != nil {
		return err
	}
	if a.Off {
		return off()
	}
	return nil
}

func off() error {
	return problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgGapReportsOff))
}

// check trims r's fields and answers 422 naming every field that is wrong
// for its kind: missing, too long, or another kind's.
func check(r GapReport) (GapReport, error) {
	trim := func(s *string) { *s = strings.TrimSpace(*s) }
	for _, s := range []*string{&r.Kind, &r.Title, &r.Happened, &r.Expected, &r.Steps, &r.Problem, &r.Solution, &r.Context} {
		trim(s)
	}
	if _, ok := fields[r.Kind]; !ok {
		return r, problem.FieldError("kind", reasons.MsgGapKindInvalid)
	}
	var errs []problem.Field
	if r.Title == "" || utf8.RuneCountInString(r.Title) > MaxTitle {
		errs = append(errs, problem.Field{Name: "title", Msg: reasons.Msg(reasons.MsgGapTitleInvalid, MaxTitle)})
	}
	for _, kind := range []string{KindBug, KindFeature} {
		for _, f := range fields[kind] {
			v := f.get(&r)
			switch {
			case kind != r.Kind && v != "":
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldNotForKind)})
			case kind != r.Kind:
			case f.required && v == "":
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldMissing)})
			case utf8.RuneCountInString(v) > MaxText:
				errs = append(errs, problem.Field{Name: f.name, Msg: reasons.Msg(reasons.MsgGapFieldTooLong, MaxText)})
			}
		}
	}
	if len(errs) > 0 {
		return r, problem.Fields(errs...)
	}
	return r, nil
}

// detailsOf is r's own kind's fields that are set, by name.
func detailsOf(r *GapReport) map[string]string {
	out := map[string]string{}
	for _, f := range fields[r.Kind] {
		if v := f.get(r); v != "" {
			out[f.name] = v
		}
	}
	return out
}

func viewOf(r store.GapReport) GapReportView {
	d := r.Details
	var issue *GapIssue
	if r.IssueNumber != 0 {
		issue = &GapIssue{Number: r.IssueNumber, URL: r.IssueURL, State: r.IssueState}
	}
	return GapReportView{
		Issue: issue,
		ID:    r.ID, Kind: r.Kind, Title: r.Title, CreatedAt: r.CreatedAt,
		Happened: d["happened"], Expected: d["expected"], Steps: d["steps"],
		Problem: d["problem"], Solution: d["solution"], Context: d["context"],
	}
}
