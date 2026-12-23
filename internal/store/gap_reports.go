package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store/dbtime"
	"github.com/nebari-dev/javo/internal/store/sqlcgen"
)

// GapReport is one row of gap_reports: a bug or a feature request a person
// reported from inside Tapas. Details holds the kind's fields, as the
// gateway checked them; the store keeps whatever it is given.
type GapReport struct {
	ID, Reporter, Kind, Title string
	Details                   map[string]string
	CreatedAt                 time.Time
	// Repository is the GitHub repository (owner/name) the form named when
	// it was sent, where it is filed; empty files it nowhere. IssueNumber
	// and IssueURL are the issue it was filed as; 0 and empty until then.
	// IssueError is the last failure to file it.
	Repository  string
	IssueNumber int64
	IssueURL    string
	IssueError  string
	// SlackError is the last failure to announce it in Slack, and
	// SlackTriedAt when announcing it was last tried; zero when never.
	SlackError   string
	SlackTriedAt time.Time
	// IssueTriedAt is when filing it was last tried; zero when never.
	IssueTriedAt time.Time
	// IssueState (open or closed) and IssueLabels are its issue as last
	// seen.
	IssueState  string
	IssueLabels []string
}

// gapReportKind names a report in the audit log.
const gapReportKind = "gap_report"

// GapReports is the gap_reports table.
type GapReports struct{ s *Store }

// GapReports returns the gap_reports table.
func (s *Store) GapReports() *GapReports { return &GapReports{s} }

// GapAttachments are what a report is sent with: the ids of pictures its
// reporter uploaded, and copies of chats.
type GapAttachments struct {
	Files []string
	Chats []GapChat
}

// GapChat is a copy of messages from one of the reporter's conversations.
// Messages is a JSON array, nil in a list; Count is how many it holds.
type GapChat struct {
	ID, Conversation, Title string
	Messages                []byte
	Count                   int64
	CreatedAt               time.Time
}

// Create stores r unless its reporter already has max reports created at or
// after since, which is ErrLimit. It takes the files named, which must be
// the reporter's own and wait for a report, else nothing is stored and the
// answer is ErrNotFound, and stores the chats. The count and the writes run
// under the reporter's write lock, so two at once cannot both pass. It is
// audited as gap_report.create, with the number of files and chats.
func (g *GapReports) Create(ctx context.Context, actor model.Actor, r GapReport, max int, since time.Time, att GapAttachments) error {
	details := r.Details
	if details == nil {
		details = map[string]string{}
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("encoding the report's details: %w", err)
	}
	return g.s.mutatePerson(ctx, actor, r.Reporter, func(q *sqlcgen.Queries) (effect, error) {
		n, err := q.CountGapReportsSince(ctx, sqlcgen.CountGapReportsSinceParams{Reporter: r.Reporter, CreatedAt: dbtime.From(since)})
		if err != nil {
			return effect{}, err
		}
		if n >= int64(max) {
			return effect{}, ErrLimit
		}
		if err := q.InsertGapReport(ctx, sqlcgen.InsertGapReportParams{
			ID: r.ID, Reporter: r.Reporter, Kind: r.Kind, Title: r.Title, Details: string(raw), CreatedAt: dbtime.From(r.CreatedAt),
			IssueRepository: r.Repository,
		}); err != nil {
			return effect{}, err
		}
		for _, id := range att.Files {
			n, err := q.TakeGapFile(ctx, sqlcgen.TakeGapFileParams{ReportID: sql.NullString{String: r.ID, Valid: true}, ID: id, Owner: r.Reporter})
			if err != nil {
				return effect{}, err
			}
			if n != 1 {
				return effect{}, ErrNotFound
			}
		}
		for i, c := range att.Chats {
			if err := q.InsertGapChat(ctx, sqlcgen.InsertGapChatParams{
				ID: c.ID, ReportID: r.ID, Conversation: c.Conversation, Title: c.Title, Messages: string(c.Messages),
				Count: c.Count, Position: int64(i), CreatedAt: dbtime.From(r.CreatedAt),
			}); err != nil {
				return effect{}, err
			}
		}
		return effect{audit: &auditRow{action: "gap_report.create", kind: gapReportKind, id: r.ID, owner: r.Reporter,
			detail: map[string]any{"kind": r.Kind, "files": len(att.Files), "chats": len(att.Chats)}}}, nil
	})
}

// Recent is how many reports reporter created at or after since: what
// Create counts against its cap.
func (g *GapReports) Recent(ctx context.Context, reporter string, since time.Time) (int, error) {
	n, err := g.s.q.CountGapReportsSince(ctx, sqlcgen.CountGapReportsSinceParams{Reporter: reporter, CreatedAt: dbtime.From(since)})
	return int(n), err
}

// Get returns the report with this id, or ErrNotFound.
func (g *GapReports) Get(ctx context.Context, id string) (GapReport, error) {
	r, err := g.s.q.GetGapReport(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return GapReport{}, ErrNotFound
	}
	if err != nil {
		return GapReport{}, err
	}
	return gapReportOf(r)
}

// ListByReporter returns reporter's reports, newest first.
func (g *GapReports) ListByReporter(ctx context.Context, reporter string) ([]GapReport, error) {
	rows, err := g.s.q.ListGapReportsByReporter(ctx, reporter)
	if err != nil {
		return nil, err
	}
	return gapReportsOf(rows)
}

// ListAll returns every report, newest first, at most limit of them: what
// the team that works on reports reads (the gateway checks who may).
func (g *GapReports) ListAll(ctx context.Context, limit int) ([]GapReport, error) {
	rows, err := g.s.q.ListGapReports(ctx, int32(limit))
	if err != nil {
		return nil, err
	}
	return gapReportsOf(rows)
}

// AuditListAll records that actor listed every report.
func (g *GapReports) AuditListAll(ctx context.Context, actor model.Actor, count int) error {
	return g.s.mutate(ctx, actor, func(*sqlcgen.Queries) (effect, error) {
		return effect{audit: &auditRow{action: "gap_report.list_all", kind: gapReportKind, detail: map[string]int{"count": count}}}, nil
	})
}

// gapReportsOf is each row as a GapReport.
func gapReportsOf(rows []sqlcgen.GapReport) ([]GapReport, error) {
	out := make([]GapReport, 0, len(rows))
	for _, r := range rows {
		rep, err := gapReportOf(r)
		if err != nil {
			return nil, err
		}
		out = append(out, rep)
	}
	return out, nil
}

func gapReportOf(r sqlcgen.GapReport) (GapReport, error) {
	var details map[string]string
	if err := json.Unmarshal([]byte(r.Details), &details); err != nil {
		return GapReport{}, fmt.Errorf("decoding the details of gap report %s: %w", r.ID, err)
	}
	labels := []string{}
	if err := json.Unmarshal([]byte(r.IssueLabels), &labels); err != nil {
		return GapReport{}, fmt.Errorf("decoding the issue labels of gap report %s: %w", r.ID, err)
	}
	return GapReport{
		ID: r.ID, Reporter: r.Reporter, Kind: r.Kind, Title: r.Title, Details: details, CreatedAt: r.CreatedAt.Time(),
		Repository: r.IssueRepository, IssueNumber: r.IssueNumber, IssueURL: r.IssueUrl, IssueError: r.IssueError, SlackError: r.SlackError, IssueTriedAt: triedAt(r.IssueTriedAt), SlackTriedAt: triedAt(r.SlackTriedAt),
		IssueState: r.IssueState, IssueLabels: labels,
	}, nil
}

// triedAt is t as a time, zero when NULL.
func triedAt(t dbtime.NullTime) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.Time()
}

// ToFile lists at most limit reports for repository created at or after
// since that are not filed as issues yet, oldest first, leaving out those
// whose last try was at or after retryBefore.
func (g *GapReports) ToFile(ctx context.Context, repository string, since, retryBefore time.Time, limit int) ([]GapReport, error) {
	rows, err := g.s.q.ListGapReportsToFile(ctx, sqlcgen.ListGapReportsToFileParams{
		IssueRepository: repository, CreatedAt: dbtime.From(since), IssueTriedAt: nullTime(retryBefore), Limit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return gapReportsOf(rows)
}

// Issued records the issue report id was filed as. A report filed already
// is ErrConflict and keeps its issue. Not audited: the controller's own
// bookkeeping.
func (g *GapReports) Issued(ctx context.Context, id string, number int64, url string) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.SetGapReportIssue(ctx, sqlcgen.SetGapReportIssueParams{IssueNumber: number, IssueUrl: url, ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		return nil
	})
}

// ToAnnounce lists at most limit reports created at or after since that
// are not announced in Slack yet, oldest first, leaving out those whose
// last try was at or after retryBefore and, with filedOnly, those not filed
// as an issue yet.
func (g *GapReports) ToAnnounce(ctx context.Context, since, retryBefore time.Time, filedOnly bool, limit int) ([]GapReport, error) {
	var least int64
	if filedOnly {
		least = 1
	}
	rows, err := g.s.q.ListGapReportsToAnnounce(ctx, sqlcgen.ListGapReportsToAnnounceParams{
		CreatedAt: dbtime.From(since), SlackTriedAt: nullTime(retryBefore), IssueNumber: least, Limit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	return gapReportsOf(rows)
}

// Announced records that report id was announced in Slack at at; one
// announced already is ErrConflict. Not audited.
func (g *GapReports) Announced(ctx context.Context, id string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		n, err := q.SetGapReportAnnounced(ctx, sqlcgen.SetGapReportAnnouncedParams{SlackPostedAt: nullTime(at), ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrConflict
		}
		return nil
	})
}

// AnnounceTrying records that announcing report id is tried at at,
// before Slack is called, so a try whose outcome is lost is known. Not
// audited.
func (g *GapReports) AnnounceTrying(ctx context.Context, id string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetGapReportAnnounceTrying(ctx, sqlcgen.SetGapReportAnnounceTryingParams{SlackTriedAt: nullTime(at), ID: id})
	})
}

// AnnounceFailed records why announcing report id failed, at at. Not audited.
func (g *GapReports) AnnounceFailed(ctx context.Context, id, why string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetGapReportAnnounceError(ctx, sqlcgen.SetGapReportAnnounceErrorParams{SlackError: why, SlackTriedAt: nullTime(at), ID: id})
	})
}

// IssueTrying records that filing report id is tried at at, before
// GitHub is called, so a try whose outcome is lost is known. Not audited.
func (g *GapReports) IssueTrying(ctx context.Context, id string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetGapReportIssueTrying(ctx, sqlcgen.SetGapReportIssueTryingParams{IssueTriedAt: nullTime(at), ID: id})
	})
}

// IssueFailed records why filing report id failed, at at. Not audited.
func (g *GapReports) IssueFailed(ctx context.Context, id, why string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetGapReportIssueError(ctx, sqlcgen.SetGapReportIssueErrorParams{IssueError: why, IssueTriedAt: nullTime(at), ID: id})
	})
}

// GapFile is a picture attached to a report. Data is nil in a list; Size
// is its length in bytes.
type GapFile struct {
	ID, Owner, Name, ContentType string
	Data                         []byte
	Size                         int64
	CreatedAt                    time.Time
}

// AddFile stores f to wait for its owner's next report. First it drops the
// owner's waiting files created before staleBefore; then, when max still
// wait, it is ErrLimit and nothing is stored. Not audited: the report that
// takes the file is.
func (g *GapReports) AddFile(ctx context.Context, f GapFile, max int, staleBefore time.Time) error {
	return g.s.mutatePerson(ctx, model.Actor{}, f.Owner, func(q *sqlcgen.Queries) (effect, error) {
		if err := q.DeleteStaleGapFiles(ctx, sqlcgen.DeleteStaleGapFilesParams{Owner: f.Owner, CreatedAt: dbtime.From(staleBefore)}); err != nil {
			return effect{}, err
		}
		n, err := q.CountWaitingGapFiles(ctx, f.Owner)
		if err != nil {
			return effect{}, err
		}
		if n >= int64(max) {
			return effect{}, ErrLimit
		}
		return effect{}, q.InsertGapFile(ctx, sqlcgen.InsertGapFileParams{
			ID: f.ID, Owner: f.Owner, Name: f.Name, ContentType: f.ContentType, Data: f.Data, CreatedAt: dbtime.From(f.CreatedAt),
		})
	})
}

// Waiting is how many of owner's files created at or after staleBefore wait
// for a report: what AddFile would count.
func (g *GapReports) Waiting(ctx context.Context, owner string, staleBefore time.Time) (int, error) {
	n, err := g.s.q.CountFreshWaitingGapFiles(ctx, sqlcgen.CountFreshWaitingGapFilesParams{Owner: owner, CreatedAt: dbtime.From(staleBefore)})
	return int(n), err
}

// Files lists the report's files, oldest first, without their bytes.
func (g *GapReports) Files(ctx context.Context, reportID string) ([]GapFile, error) {
	rows, err := g.s.q.ListGapFiles(ctx, sql.NullString{String: reportID, Valid: true})
	if err != nil {
		return nil, err
	}
	out := make([]GapFile, 0, len(rows))
	for _, r := range rows {
		out = append(out, GapFile{ID: r.ID, Name: r.Name, ContentType: r.ContentType, Size: r.Size, CreatedAt: r.CreatedAt.Time()})
	}
	return out, nil
}

// File returns one file of the report with its bytes, or ErrNotFound.
func (g *GapReports) File(ctx context.Context, reportID, id string) (GapFile, error) {
	r, err := g.s.q.GetGapFile(ctx, sqlcgen.GetGapFileParams{ReportID: sql.NullString{String: reportID, Valid: true}, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return GapFile{}, ErrNotFound
	}
	if err != nil {
		return GapFile{}, err
	}
	return GapFile{ID: r.ID, Owner: r.Owner, Name: r.Name, ContentType: r.ContentType, Data: r.Data, Size: int64(len(r.Data)), CreatedAt: r.CreatedAt.Time()}, nil
}

// Chats lists the report's chats, in the order they were sent, without
// their messages.
func (g *GapReports) Chats(ctx context.Context, reportID string) ([]GapChat, error) {
	rows, err := g.s.q.ListGapChats(ctx, reportID)
	if err != nil {
		return nil, err
	}
	out := make([]GapChat, 0, len(rows))
	for _, r := range rows {
		out = append(out, GapChat{ID: r.ID, Conversation: r.Conversation, Title: r.Title, Count: r.Count, CreatedAt: r.CreatedAt.Time()})
	}
	return out, nil
}

// Chat returns one chat of the report with its messages, or ErrNotFound.
func (g *GapReports) Chat(ctx context.Context, reportID, id string) (GapChat, error) {
	r, err := g.s.q.GetGapChat(ctx, sqlcgen.GetGapChatParams{ReportID: reportID, ID: id})
	if errors.Is(err, sql.ErrNoRows) {
		return GapChat{}, ErrNotFound
	}
	if err != nil {
		return GapChat{}, err
	}
	return GapChat{ID: r.ID, Conversation: r.Conversation, Title: r.Title, Messages: []byte(r.Messages), Count: r.Count, CreatedAt: r.CreatedAt.Time()}, nil
}

// AuditRead records that actor, who is not its reporter, read the report,
// or one of its attachments (what names it, such as {"file": id}): audited
// as gap_report.read. Nothing else is written.
func (g *GapReports) AuditRead(ctx context.Context, actor model.Actor, r GapReport, what map[string]string) error {
	var detail any
	if len(what) > 0 {
		detail = what
	}
	return g.s.mutate(ctx, actor, func(*sqlcgen.Queries) (effect, error) {
		return effect{audit: &auditRow{action: "gap_report.read", kind: gapReportKind, id: r.ID, owner: r.Reporter, detail: detail}}, nil
	})
}

// GapUpdate is something that happened on a report's issue: Kind comment
// (Author wrote Text), closed (Text the reason), reopened or labels (Text
// the labels now). Source names what it came from, unique per report.
type GapUpdate struct {
	ID, ReportID, Source, Kind, Author, Text string
	At                                       time.Time
	// Seen is set once the reporter opened the report after it.
	Seen bool
}

// GapUnseen is a reporter's report with Count updates they have not seen.
type GapUnseen struct {
	ReportID, Title string
	Count           int
}

// ByIssue is the report filed as issue number of repository, or
// ErrNotFound.
func (g *GapReports) ByIssue(ctx context.Context, repository string, number int64) (GapReport, error) {
	r, err := g.s.q.GetGapReportByIssue(ctx, sqlcgen.GetGapReportByIssueParams{IssueRepository: repository, IssueNumber: number})
	if errors.Is(err, sql.ErrNoRows) {
		return GapReport{}, ErrNotFound
	}
	if err != nil {
		return GapReport{}, err
	}
	return gapReportOf(r)
}

// Record stores what was seen on report id's issue: its state and labels
// now, the updates whose source the report does not have yet, and the new
// text of one it has whose text changed (an edited comment), which is
// unseen again, in one transaction. It answers how many updates were added
// or changed. Not audited: the controller's own bookkeeping.
func (g *GapReports) Record(ctx context.Context, id, state string, labels []string, updates []GapUpdate) (int, error) {
	if labels == nil {
		labels = []string{}
	}
	raw, err := json.Marshal(labels)
	if err != nil {
		return 0, err
	}
	added := 0
	err = g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		added = 0
		for _, u := range updates {
			n, err := q.InsertGapUpdate(ctx, sqlcgen.InsertGapUpdateParams{
				ID: u.ID, ReportID: id, Source: u.Source, Kind: u.Kind, Author: u.Author, Text: u.Text, At: dbtime.From(u.At),
			})
			if err != nil {
				return err
			}
			added += int(n)
		}
		return q.SetGapReportIssueSeen(ctx, sqlcgen.SetGapReportIssueSeenParams{IssueState: state, IssueLabels: string(raw), ID: id})
	})
	return added, err
}

// Updates lists what happened on report id's issue, oldest first.
func (g *GapReports) Updates(ctx context.Context, reportID string) ([]GapUpdate, error) {
	rows, err := g.s.q.ListGapUpdates(ctx, reportID)
	if err != nil {
		return nil, err
	}
	out := make([]GapUpdate, 0, len(rows))
	for _, r := range rows {
		out = append(out, GapUpdate{ID: r.ID, ReportID: r.ReportID, Source: r.Source, Kind: r.Kind, Author: r.Author, Text: r.Text,
			At: r.At.Time(), Seen: r.SeenAt.Valid})
	}
	return out, nil
}

// Unseen lists reporter's reports with updates they have not seen.
func (g *GapReports) Unseen(ctx context.Context, reporter string) ([]GapUnseen, error) {
	rows, err := g.s.q.ListUnseenGapUpdates(ctx, reporter)
	if err != nil {
		return nil, err
	}
	out := make([]GapUnseen, 0, len(rows))
	for _, r := range rows {
		out = append(out, GapUnseen{ReportID: r.ID, Title: r.Title, Count: int(r.Updates)})
	}
	return out, nil
}

// MarkSeen marks report id's updates seen at at. Not audited.
func (g *GapReports) MarkSeen(ctx context.Context, reportID string, at time.Time) error {
	return g.s.inTx(ctx, func(q *sqlcgen.Queries) error {
		return q.SetGapUpdatesSeen(ctx, sqlcgen.SetGapUpdatesSeenParams{SeenAt: nullTime(at), ReportID: reportID})
	})
}

// DeleteFor deletes every report of reporter (their account is being
// removed), with what is attached to them and the screenshots they
// uploaded for a report not sent, and returns how many. Issues
// filed on GitHub stay there. It is audited as gap_report.delete_all.
func (g *GapReports) DeleteFor(ctx context.Context, actor model.Actor, reporter string) (int64, error) {
	var n int64
	err := g.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
		// Screenshots uploaded for a report never sent go too.
		if err := q.DeleteWaitingGapFiles(ctx, reporter); err != nil {
			return effect{}, err
		}
		var err error
		if n, err = q.DeleteGapReportsByReporter(ctx, reporter); err != nil {
			return effect{}, err
		}
		return effect{audit: &auditRow{action: "gap_report.delete_all", kind: gapReportKind, owner: reporter, detail: map[string]int64{"count": n}}}, nil
	})
	return n, err
}

// DeleteClosed deletes at most limit reports whose issue is closed and was
// last closed before closedBefore (gapReports.retention.closedDays), with
// what is attached to them, and answers how many. Each is audited as
// gap_report.delete by actor, with detail reason retention.
func (g *GapReports) DeleteClosed(ctx context.Context, actor model.Actor, closedBefore time.Time, limit int) (int, error) {
	rows, err := g.s.q.ListGapReportsClosedBefore(ctx, sqlcgen.ListGapReportsClosedBeforeParams{At: dbtime.From(closedBefore), Limit: int32(limit)})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows {
		deleted := false
		err := g.s.mutate(ctx, actor, func(q *sqlcgen.Queries) (effect, error) {
			gone, err := q.DeleteClosedGapReport(ctx, r.ID)
			if deleted = gone > 0; err != nil || !deleted {
				// Reopened since it was listed: kept.
				return effect{}, err
			}
			return effect{audit: &auditRow{action: "gap_report.delete", kind: gapReportKind, id: r.ID, owner: r.Reporter, detail: map[string]string{"reason": "retention"}}}, nil
		})
		if err != nil {
			return n, err
		}
		if deleted {
			n++
		}
	}
	return n, nil
}
