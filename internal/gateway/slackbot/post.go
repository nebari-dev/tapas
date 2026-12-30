package slackbot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/store"
)

// The buttons of the card that shows a person what their agent asks to post
// in the channel they asked it in. A button's value is the post's id
// (store.SlackPosts) with the app's stamp.
const (
	PostAction   = "post_send"
	CancelAction = "post_cancel"
)

// maxPost is the most text of a post the agent proposes, in characters: a
// card shows all of it, and so does a post where Slack takes no blocks.
const maxPost = maxPlain

// postHold is how long a gateway has a pressed post for itself: longer than
// posting it can take.
const postHold = shareTimeout + 4*replyTimeout

// outgoing is what is posted in a channel once its person pressed, as kept
// until then.
type outgoing struct {
	// Text is Markdown, and Question what a shared answer asks.
	Text     string      `json:"text"`
	Question *chat.Asked `json:"question,omitempty"`
	Files    []homeFile  `json:"files,omitempty"`
	// Channel is where it goes, Thread the thread there, "" for a new
	// message; User is the person's Slack account.
	Channel string `json:"channel"`
	Thread  string `json:"thread,omitempty"`
	User    string `json:"user"`
	// Offer is the id on the buttons of a shared answer (ShareAction), which
	// come back when it is canceled.
	Offer string `json:"offer,omitempty"`
}

// homeFile is a file of the person's home as they were shown it: Sum is its
// SHA-256.
type homeFile struct {
	Path string `json:"path"`
	Sum  string `json:"sum"`
}

func (f homeFile) name() string { return nameOf(f.Path) }

func nameOf(p string) string { return strings.Map(oneLine, path.Base(p)) }

// errChanged is a file that is not the one the person was shown.
type errChanged struct{ name string }

func (e errChanged) Error() string { return "slackbot: " + e.name + " changed" }

// errUnread is a file of the home that could not be read.
type errUnread struct {
	name string
	err  error
}

func (e errUnread) Error() string { return "slackbot: file unread: " + e.err.Error() }

// sumOf is the SHA-256 of the file p of the home of the person in pctx, or
// why it cannot be posted, for them.
func (h *Handler) sumOf(pctx context.Context, p string) (sum, problem string) {
	name := nameOf(p)
	if !sendable(p) || hides(path.Base(p)) {
		return "", name + " is not a file I may send"
	}
	body, size, err := h.c.Chat.OpenFile(pctx, p)
	if err != nil {
		slog.Warn("slack.file_unread", "err", err)
		return "", "I could not read " + name
	}
	defer body.Close()
	switch {
	case size == 0:
		return "", name + " has nothing in it"
	case size > maxSharedBytes:
		return "", name + " is over 50 MiB"
	}
	all := sha256.New()
	if n, err := io.Copy(all, io.LimitReader(body, size)); err != nil || n != size {
		slog.Warn("slack.file_unread", "err", err)
		return "", "I could not read " + name
	}
	return hex.EncodeToString(all.Sum(nil)), ""
}

// prepare is p as it would be posted from place for the Slack user user, or
// why it cannot be, for them.
func (h *Handler) prepare(pctx context.Context, p chat.Post, place, user string) (out outgoing, problem string) {
	at := placePattern.FindStringSubmatch(place)
	out = outgoing{Text: p.Text, Channel: at[1], User: user}
	if p.Place != chat.PlaceChannel {
		out.Thread = at[2] + "." + at[3]
	}
	switch {
	case strings.TrimSpace(p.Text) == "":
		return out, "it has no text"
	case utf8.RuneCountInString(p.Text) > maxPost:
		return out, fmt.Sprintf("it is longer than %d characters", maxPost)
	case hides(p.Text):
		return out, "its text has characters that do not show"
	case len(p.Files) > maxShared:
		return out, fmt.Sprintf("a post takes at most %d files", maxShared)
	}
	for _, f := range p.Files {
		sum, problem := h.sumOf(pctx, f)
		if problem != "" {
			return out, problem
		}
		out.Files = append(out.Files, homeFile{f, sum})
	}
	return out, ""
}

// proposePosts shows the person in pctx each of posts, which their agent
// asks to post in the channel m's thread is about, on a card to press: the
// system says which channel, never the agent.
func (h *Handler) proposePosts(ctx, pctx context.Context, m Message, posts []chat.Post) {
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	place := h.source(ctx, keys, m)
	if !placePattern.MatchString(place) {
		h.reply(ctx, m, "I can only post in a channel you asked me in. Mention me there and ask again.")
		return
	}
	pctx, cancel := context.WithTimeout(pctx, shareTimeout)
	defer cancel()
	for i, p := range posts {
		out, problem := h.prepare(pctx, p, place, m.user)
		if problem != "" {
			h.reply(ctx, m, "I could not prepare the post for <#"+out.Channel+">: "+escape(problem)+".")
			continue
		}
		// The same when the work on m is done again: both cards post it once.
		row, err := h.addPost(ctx, postID(m.event, strconv.Itoa(i)), m.Person, out)
		if err == nil && row.State == store.SlackPostWaiting {
			err = json.Unmarshal(row.Post, &out)
		}
		if err != nil {
			slog.Error("slack.post_record", "err", err)
			h.reply(ctx, m, wentWrong)
			continue
		}
		if row.State == store.SlackPostWaiting {
			h.post(ctx, m, postCard(out, row.ID, m.Channel, keys.signing))
		}
	}
}

// postID is the id of a post, the same for the same parts.
func postID(parts ...string) string {
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:16])
}

func (h *Handler) addPost(ctx context.Context, id, person string, out outgoing) (store.SlackPost, error) {
	b, err := json.Marshal(out)
	if err != nil {
		return store.SlackPost{}, err
	}
	return h.c.DB.SlackPosts().Add(ctx, id, person, b, h.c.Now())
}

// postCard shows out, the post id, with buttons stamped with key for the
// direct messages channel. Its text is shown as it is written, not as Slack
// will format it: so nothing in it is out of sight, such as the address
// behind a link's words.
func postCard(out outgoing, id, channel string, key []byte) message {
	where := "<#" + out.Channel + ">"
	head := "Post this in " + where + ", as a new message?"
	if out.Thread != "" {
		head = "Post this in " + where + ", in the thread you asked in?"
	}
	blocks := []any{map[string]any{"type": "section", "text": mrkdwn("*" + head + "*")}}
	text, _ := cut(quiet(out.Text), maxAnswer)
	if text != "" {
		blocks = append(blocks, lined(text))
	}
	if out.Question != nil {
		blocks = append(blocks, map[string]any{"type": "section", "expand": true, "text": mrkdwn(askedLines(out.Question))})
	}
	if len(out.Files) > 0 {
		blocks = append(blocks, lined("With "+strings.Join(namesOf(out.Files), ", ")))
	}
	send := map[string]any{"type": "button", "text": plain("Post"), "style": "primary", "action_id": PostAction, "value": stamp(key, PostAction, channel, id)}
	cancel := map[string]any{"type": "button", "text": plain("Cancel"), "action_id": CancelAction, "value": stamp(key, CancelAction, channel, id)}
	return message{text: head, blocks: append(blocks,
		footnote(mrkdwn("This is the text as written, with every address in full. Slack formats it once it is posted. Everyone in "+where+" can read it. It will say: "+sharedBy(out.User))),
		map[string]any{"type": "actions", "elements": []any{send, cancel}},
	)}
}

// audited is what the audit log says of out and of what became of it: which
// files it has, by name and digest, and not what it says.
func (out outgoing) audited(outcome, why string) map[string]any {
	d := map[string]any{"channel": out.Channel, "place": "channel"}
	if out.Thread != "" {
		d["place"], d["thread"] = "thread", out.Thread
	}
	if len(out.Files) > 0 {
		files := make([]map[string]string, len(out.Files))
		for i, f := range out.Files {
			files[i] = map[string]string{"name": f.name(), "sha256": f.Sum}
		}
		d["files"] = files
	}
	if outcome != "" {
		d["outcome"] = outcome
	}
	if why != "" {
		d["reason"] = why
	}
	return d
}

func namesOf(files []homeFile) []string {
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = f.name()
	}
	return names
}

// decidePost posts the post id, or cancels it, for the person whose Slack
// account user pressed its card ts.
func (h *Handler) decidePost(ctx context.Context, m Message, user, id, ts string, send bool) {
	c, person, ok := h.known(ctx, m, user)
	if !ok {
		return
	}
	m.Person, m.user = person, user
	if !send {
		h.cancelPost(ctx, m, id, ts)
		return
	}
	if pctx, ok := h.as(ctx, c, m); ok {
		h.pressed(ctx, pctx, m, id, ts)
	}
}

// cancelPost ends the post id of m's person, whose card ts they pressed; an
// answer is offered again.
func (h *Handler) cancelPost(ctx context.Context, m Message, id, ts string) {
	posts := h.c.DB.SlackPosts()
	said := message{text: "Canceled. Nothing was posted."}
	row, err := posts.Get(ctx, id, m.Person)
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.update(ctx, m, ts, said)
		return
	case err == nil && row.State != store.SlackPostWaiting:
		return
	}
	var out outgoing
	ok := false
	if err == nil {
		err = json.Unmarshal(row.Post, &out)
	}
	if err == nil {
		ok, err = posts.Cancel(ctx, id, m.Person, out.Offer != "", out.audited("", ""))
	}
	if err != nil {
		slog.Error("slack.post_record", "err", err)
		h.reply(ctx, m, wentWrong)
		return
	}
	if !ok {
		return
	}
	if keys, err := h.keys.load(); err == nil && out.Offer != "" {
		said = offerCard(out.Channel, out.Offer, namesOf(out.Files), m.Channel, keys.signing)
	}
	h.update(ctx, m, ts, said)
}

// pressed posts the post id of the person in pctx, whose card ts they
// pressed, unless a press before was taken.
func (h *Handler) pressed(ctx, pctx context.Context, m Message, id, ts string) {
	posts := h.c.DB.SlackPosts()
	first, err := posts.Press(ctx, id, m.Person, m.thread()+"/"+ts, h.c.Now().Add(postHold))
	var row store.SlackPost
	if err == nil {
		row, err = posts.Get(ctx, id, m.Person)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		h.reply(ctx, m, "That card is too old. Ask for the post again.")
	case err != nil:
		slog.Error("slack.post_record", "err", err)
		h.reply(ctx, m, wentWrong)
	case first:
		h.publish(ctx, pctx, m, ts, row)
	case row.State == store.SlackPostEnded:
		h.reply(ctx, m, "That was posted or canceled already.")
	}
}

// resumePosts goes on with the posts that were pressed on a gateway that
// stopped. One Slack was being asked to post may be there: it is not posted
// again, and its person is told.
func (h *Handler) resumePosts(ctx context.Context) {
	rows, err := h.c.DB.SlackPosts().Claim(ctx, h.c.Now(), h.c.Now().Add(postHold), maxTurns)
	if err != nil && ctx.Err() == nil {
		slog.Error("slack.post_record", "err", err)
	}
	for _, row := range rows {
		var out outgoing
		at := strings.Split(row.Card, "/")
		if json.Unmarshal(row.Post, &out) != nil || len(at) != 3 {
			slog.Error("slack.post_unread", "post", row.ID)
			h.endPost(ctx, row, row.State, map[string]any{"outcome": "refused", "reason": "unreadable"})
			continue
		}
		m := Message{Person: row.Person, user: out.User, Channel: at[0], ThreadTS: at[1]}
		h.wg.Go(func() {
			ctx := context.WithoutCancel(ctx)
			if row.State == store.SlackPostSending {
				h.endPost(ctx, row, row.State, out.audited("unconfirmed", "gateway_stopped"))
				h.update(ctx, m, at[2], unconfirmed(out))
				return
			}
			c, person, ok := h.known(ctx, m, out.User)
			var pctx context.Context
			if ok = ok && person == row.Person; ok {
				pctx, ok = h.as(ctx, c, m)
			}
			if !ok {
				h.reopen(ctx, m, at[2], row.ID, out, "not_allowed")
				return
			}
			h.publish(ctx, pctx, m, at[2], row)
		})
	}
}

func unconfirmed(out outgoing) message {
	return message{text: "Slack did not confirm the post, so it may be in <#" + out.Channel + ">. Look there before you ask for it again."}
}

func (h *Handler) endPost(ctx context.Context, row store.SlackPost, from int64, detail map[string]any) {
	if _, err := h.c.DB.SlackPosts().End(ctx, row.ID, row.Person, from, detail); err != nil {
		slog.Error("slack.post_record", "err", err)
	}
}

// reopen has the post id, of which nothing is posted, wait for another
// press on its card ts; why says, for the audit log, what stopped it.
func (h *Handler) reopen(ctx context.Context, m Message, ts, id string, out outgoing, why string) {
	if err := h.c.DB.SlackPosts().Reopen(ctx, id, m.Person, out.audited("refused", why)); err != nil {
		slog.Error("slack.post_record", "err", err)
	}
	keys, err := h.keys.load()
	if err != nil {
		return
	}
	h.update(ctx, m, ts, postCard(out, id, m.Channel, keys.signing))
}

// publish posts row, pressed on the card ts by the person in pctx, whom m
// is about, and has the card say so with a link. Its files are sent to
// Slack first, where nobody sees them until they are shared, so that one
// that is not what the person was shown stops all of it. The text goes
// first, then the files under it, as Slack names no address for those; when
// Slack refuses them the text is taken back.
func (h *Handler) publish(ctx, pctx context.Context, m Message, ts string, row store.SlackPost) {
	posts := h.c.DB.SlackPosts()
	var out outgoing
	if err := json.Unmarshal(row.Post, &out); err != nil {
		slog.Error("slack.post_unread", "post", row.ID, "err", err)
		h.endPost(ctx, row, store.SlackPostPressed, map[string]any{"outcome": "refused", "reason": "unreadable"})
		h.reply(ctx, m, wentWrong)
		return
	}
	where := "<#" + out.Channel + ">"
	failed := func(why, code string) {
		h.reopen(ctx, m, ts, row.ID, out, code)
		h.reply(ctx, m, "I could not post in "+where+": "+why+". Nothing was posted. Press the button again to try once more.")
	}
	keys, err := h.keys.load()
	if err != nil {
		failed("the Slack app is not set up", "no_secret")
		return
	}
	h.update(ctx, m, ts, message{text: "Posting in " + where + "."})
	files, err := h.stage(pctx, keys.token, out.Files)
	if err != nil {
		slog.Warn("slack.post_not_sent", "person", m.Person, "err", err)
		var changed errChanged
		switch {
		case h.working.Err() != nil:
			// The next gateway goes on.
			if err := posts.Release(ctx, row.ID); err != nil {
				slog.Error("slack.post_record", "err", err)
			}
		case errors.As(err, &changed):
			h.endPost(ctx, row, store.SlackPostPressed, out.audited("changed", ""))
			h.update(ctx, m, ts, message{text: "Not posted: " + escape(changed.name) + " changed after you were shown it. Ask for it again."})
		default:
			failed(whyNot(err), codeOf(err))
		}
		return
	}
	// From here on it may be posted, whatever becomes of this gateway.
	if ok, err := posts.Send(ctx, row.ID); err != nil {
		slog.Error("slack.post_record", "err", err)
		failed("something went wrong here", "server_error")
		return
	} else if !ok {
		return
	}
	bounded := func(do func(context.Context) error) error {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyTimeout)
		defer cancel()
		return do(ctx)
	}
	var posted string
	err = bounded(func(ctx context.Context) (err error) {
		posted, err = h.api.post(ctx, keys.token, out.Channel, out.Thread, sharedMessage(quiet(out.Text), out.Question, out.User))
		return err
	})
	if err != nil {
		slog.Warn("slack.post_failed", "person", m.Person, "channel", out.Channel, "err", err)
		if refused(err) {
			failed(whyNot(err), codeOf(err))
			return
		}
		h.endPost(ctx, row, store.SlackPostSending, out.audited("unconfirmed", codeOf(err)))
		h.update(ctx, m, ts, unconfirmed(out))
		return
	}
	said, became := "Posted in "+where+".", out.audited("posted", "")
	if len(files) > 0 {
		err = bounded(func(ctx context.Context) error {
			return h.api.complete(ctx, keys.token, out.Channel, out.Thread, files)
		})
	}
	if err != nil {
		slog.Warn("slack.post_files_failed", "person", m.Person, "channel", out.Channel, "err", err)
		if refused(err) {
			if bounded(func(ctx context.Context) error { return h.api.delete(ctx, keys.token, out.Channel, posted) }) == nil {
				failed(whyNot(err), codeOf(err))
				return
			}
			said += " Its files are not there: " + whyNot(err) + "."
			became = out.audited("without_files", codeOf(err))
		} else {
			became = out.audited("unconfirmed", codeOf(err))
			said += " Slack did not confirm its files, so look whether they are there."
		}
	}
	became["ts"] = posted
	h.endPost(ctx, row, store.SlackPostSending, became)
	_ = bounded(func(ctx context.Context) error {
		url, err := h.api.permalink(ctx, keys.token, out.Channel, posted)
		if err == nil && strings.HasPrefix(url, "https://") {
			said += " " + link(url, "Open it")
		}
		return err
	})
	h.update(ctx, m, ts, message{text: said})
}

// stage sends files, of the home of the person in pctx, to Slack, where
// nobody sees them until complete; not when this gateway stops. An
// errChanged when the bytes sent are not those the person was shown.
func (h *Handler) stage(pctx context.Context, token string, files []homeFile) ([]slackUpload, error) {
	ctx, cancel := context.WithTimeout(pctx, shareTimeout)
	defer cancel()
	defer context.AfterFunc(h.working, cancel)()
	var out []slackUpload
	for _, f := range files {
		up, err := h.stageOne(ctx, token, f)
		if err != nil {
			return nil, err
		}
		out = append(out, up)
	}
	return out, nil
}

func (h *Handler) stageOne(ctx context.Context, token string, f homeFile) (slackUpload, error) {
	body, size, err := h.c.Chat.OpenFile(ctx, f.Path)
	if err != nil {
		return slackUpload{}, errUnread{f.name(), err}
	}
	defer body.Close()
	if size == 0 || size > maxSharedBytes {
		return slackUpload{}, errChanged{f.name()}
	}
	up, sum, err := h.api.put(ctx, token, f.name(), size, body)
	if err == nil && sum != f.Sum {
		err = errChanged{f.name()}
	}
	return up, err
}

// refused reports whether Slack said it did not do what failed with err;
// else it may have.
func refused(err error) bool {
	var e *slackError
	return errors.As(err, &e) && (e.code != "" && e.status >= 200 && e.status < 500 || e.status == http.StatusTooManyRequests)
}

// codeOf is why a post was not taken, for the audit log: Slack's own word
// for it, or ours.
func codeOf(err error) string {
	var unread errUnread
	var e *slackError
	switch {
	case errors.As(err, &unread):
		return "file_unread"
	case !errors.As(err, &e) || e.status == 0 || e.status >= 500:
		return "no_answer"
	case e.code == "":
		return "rate_limited"
	}
	return e.code
}

// whyNot is why Slack did not take a post, for its person.
func whyNot(err error) string {
	var unread errUnread
	if errors.As(err, &unread) {
		return "I could not read " + escape(unread.name) + " from your files"
	}
	var e *slackError
	if !errors.As(err, &e) || e.status == 0 || e.status >= 500 {
		return "Slack did not answer"
	}
	switch e.code {
	case "not_in_channel", "channel_not_found":
		return "the app is not in that channel. Invite it there first"
	case "is_archived":
		return "the channel is archived"
	case "missing_scope":
		return "an admin must give the Slack app the files:write permission"
	case "restricted_action", "posting_to_channel_denied", "no_permission":
		return "Slack does not let the app post there"
	case "file_upload_size_restricted", "storage_limit_reached":
		return "Slack does not take a file of that size"
	}
	if e.status == http.StatusTooManyRequests {
		return "Slack takes no more posts right now"
	}
	return "Slack refused it (" + escape(e.code) + ")"
}
