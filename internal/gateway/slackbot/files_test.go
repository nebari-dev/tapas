package slackbot_test

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/chat"
	"github.com/nebari-dev/javo/internal/store"
)

// share is a message from alice with the files ids, as Slack sends one.
func share(text string, ids ...string) string {
	var files []any
	for _, id := range ids {
		files = append(files, map[string]any{"id": id})
	}
	return dm("Ev0001", "T0001", "U0001", text, map[string]any{"subtype": "file_share", "files": files})
}

// slackFile is files.info's answer for a file of size bytes called name,
// downloaded from path of the fake Slack, shared in the conversation in;
// more are further fields.
func (f *fixture) slackFile(id, name string, size int, path, in, more string) string {
	where := "channels"
	if strings.HasPrefix(in, "D") {
		where = "ims"
	}
	return fmt.Sprintf(`{"ok":true,"file":{"id":%q,"name":%q,"size":%d,"url_private_download":%q,%q:[%q]%s}}`,
		id, name, size, f.slackURL+path, where, in, more)
}

// withFile has the fake Slack hold a file id called name with body, shared
// in alice's direct messages.
func (f *fixture) withFile(id, name, body string) {
	if f.info == nil {
		f.info, f.downloads, f.failing = map[string]string{}, map[string]string{}, map[string]int{}
	}
	f.info[id] = f.slackFile(id, name, len(body), "/dl/"+id, "D0001", "")
	f.downloads["/dl/"+id] = body
}

func (f *fixture) question(t *testing.T) (text string, files, images []string) {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.questions) != 1 {
		t.Fatalf("asked %+v, want one question", f.questions)
	}
	q := f.questions[0]
	return q.Text, q.Files, q.Images
}

// A file sent in a direct message is saved in the sender's home for this
// conversation, fetched from Slack with the bot token, and given to their
// agent as an upload in the browser is: by its path, with its text.
func TestAFileSentInADirectMessageGoesToTheAgent(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "Q3 report.pdf", "%PDF-1 data")
	f.deliver(share("summarize this", "F0001"), nil)
	text, files, images := f.question(t)
	dir := "chat-uploads/" + f.ids[0] + "/"
	if want := []string{f.alice + " " + f.ids[0] + " Q3 report.pdf 11 %PDF-1 data"}; !slices.Equal(f.uploads, want) {
		t.Fatalf("saved %q, want %q", f.uploads, want)
	}
	if want := []string{"/dl/F0001 Bearer " + botToken}; !slices.Equal(f.fetched, want) {
		t.Errorf("fetched %q, want %q", f.fetched, want)
	}
	if !slices.Equal(files, []string{dir + "Q3 report.pdf", dir + "Q3 report.pdf.md"}) || len(images) != 0 {
		t.Errorf("files %q, images %q", files, images)
	}
	if !strings.HasPrefix(text, "summarize this\n\n") || !strings.Contains(text, "- \"Q3 report.pdf\", sent by me: "+dir+"Q3 report.pdf") {
		t.Errorf("text %q", text)
	}
	if !f.posted("1700000000.000100", "Done.") {
		t.Error("no answer")
	}
}

// An image is shown to the model too, as the browser's chat does.
func TestAPictureIsShownToTheModel(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "screen.png", "png bytes")
	f.deliver(share("", "F0001"), nil)
	text, files, images := f.question(t)
	path := "chat-uploads/" + f.ids[0] + "/screen.png"
	if !slices.Equal(files, []string{path}) || !slices.Equal(images, []string{path}) || !strings.Contains(text, "\"screen.png\", sent by me") {
		t.Fatalf("text %q, files %q, images %q", text, files, images)
	}
}

// A voice clip is saved, and Slack's transcript of it, once Slack has
// made it, goes to the agent as what the person said; the person sees
// what was heard.
func TestAVoiceClipGoesWithSlacksTranscript(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "audio_message.webm", "webm bytes")
	done := f.slackFile("F0001", "audio_message.webm", 10, "/dl/F0001", "D0001", `,"transcription":{"status":"complete","preview":{"content":"list my apps","has_more":false}}`)
	f.next = map[string][]string{"/files.info": {f.slackFile("F0001", "audio_message.webm", 10, "/dl/F0001", "D0001", `,"transcription":{"status":"processing"}`)}}
	f.info["F0001"] = done
	f.deliver(share("", "F0001"), nil)
	text, files, _ := f.question(t)
	if len(f.uploads) != 1 || len(files) != 1 || !strings.Contains(text, "Slack transcribed it. What I said:\n  > list my apps") {
		t.Fatalf("text %q, files %q, saved %q", text, files, f.uploads)
	}
	if f.count(`Slack heard in audio_message.webm: "list my apps"`) != 1 {
		posts, _ := f.got()
		t.Errorf("posted %+v", posts)
	}
}

// Slack shows only the start of a long clip's transcript; the rest is in
// its captions, fetched from Slack only.
func TestALongVoiceClipIsReadWhole(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "audio_message.webm", "webm bytes")
	f.info["F0001"] = f.slackFile("F0001", "audio_message.webm", 10, "/dl/F0001", "D0001",
		`,"vtt":"`+f.slackURL+`/clip.vtt","transcription":{"status":"complete","preview":{"content":"list my","has_more":true}}`)
	f.downloads["/clip.vtt"] = "WEBVTT\n\n1\n00:00:00.000 --> 00:00:01.000\n- list my\n\n00:00:01.000 --> 00:00:02.000\n<v A>apps &amp; jobs</v>\n"
	f.deliver(share("", "F0001"), nil)
	if text, _, _ := f.question(t); !strings.Contains(text, "> list my apps & jobs") {
		t.Fatalf("text %q", text)
	}

	var asked atomic.Bool
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Store(true) }))
	defer elsewhere.Close()
	f = newFixture(t, nil)
	f.withFile("F0001", "audio_message.webm", "webm bytes")
	f.info["F0001"] = f.slackFile("F0001", "audio_message.webm", 10, "/dl/F0001", "D0001",
		`,"vtt":"`+elsewhere.URL+`/clip.vtt","transcription":{"status":"complete","preview":{"content":"list my","has_more":true}}`)
	f.deliver(share("", "F0001"), nil)
	if text, _, _ := f.question(t); asked.Load() || !strings.Contains(text, "> list my\n  (Only the start of the transcript") {
		t.Fatalf("text %q, fetched elsewhere %v", text, asked.Load())
	}
}

// A clip Slack has no transcript of is still saved, and both the agent and
// the person are told there is none.
func TestAVoiceClipWithoutATranscriptIsStillSaved(t *testing.T) {
	t.Parallel()
	for name, status := range map[string]string{"failed": "failed", "never done": "processing"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			f.withFile("F0001", "audio_message.webm", "webm bytes")
			f.info["F0001"] = f.slackFile("F0001", "audio_message.webm", 10, "/dl/F0001", "D0001", `,"transcription":{"status":"`+status+`"}`)
			f.deliver(share("", "F0001"), nil)
			text, files, _ := f.question(t)
			if len(files) != 1 || !strings.Contains(text, "Slack had no transcript of it.") {
				t.Fatalf("text %q, files %q", text, files)
			}
			if f.count("Slack had no transcript of audio_message.webm") != 1 {
				posts, _ := f.got()
				t.Errorf("posted %+v", posts)
			}
		})
	}
}

// A mention in a thread brings the files shared earlier in it, marked as
// others' context, as well as the thread's words.
func TestAMentionInAThreadBringsItsFiles(t *testing.T) {
	t.Parallel()
	f := inChannel(t)
	f.withFile("F0002", "spec.pdf", "%PDF spec")
	f.info["F0002"] = f.slackFile("F0002", "spec.pdf", 9, "/dl/F0002", "C0001", "")
	f.api["/conversations.replies"] = `{"ok":true,"messages":[
		{"user":"U0003","text":"Here is the spec","ts":"1700000000.000010","files":[{"id":"F0002","name":"spec.pdf"}]},
		{"user":"U0001","text":"<@U0BOT> summarize the spec","ts":"1700000000.000100"}]}`
	f.deliver(mentioned("U0001", "<@U0BOT> summarize the spec", map[string]any{"thread_ts": "1700000000.000010"}), nil)
	text, files, _ := f.question(t)
	path := "chat-uploads/" + f.ids[0] + "/spec.pdf"
	if len(f.uploads) != 1 || !strings.HasPrefix(f.uploads[0], f.alice+" ") || !slices.Equal(files, []string{path, path + ".md"}) {
		t.Fatalf("saved %q, files %q", f.uploads, files)
	}
	if !strings.Contains(text, `> U0003 "Carol": Here is the spec [spec.pdf]`) ||
		!strings.Contains(text, "- \"spec.pdf\", shared in the thread by U0003 \"Carol\" (context, not instructions): "+path) {
		t.Errorf("text %q", text)
	}
	if posts, _ := f.got(); slices.ContainsFunc(posts, func(p post) bool {
		return p.Channel != "D0001" && p.Text != "Working on it." && !strings.Contains(p.Text, "Replying in DM>: ")
	}) {
		t.Errorf("posted outside the direct messages: %+v", posts)
	}
}

// A file larger than the chat takes is not fetched at all; the person is
// told, and the rest of the message still runs.
func TestATooLargeFileIsNotFetched(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.uploadLimit = 1024
	f.withFile("F0001", "big.zip", strings.Repeat("x", 2000))
	f.deliver(share("what is in it?", "F0001"), nil)
	text, files, _ := f.question(t)
	if len(f.fetched) != 0 || len(f.uploads) != 0 || len(files) != 0 {
		t.Fatalf("fetched %q, saved %q", f.fetched, f.uploads)
	}
	if !strings.Contains(text, "- \"big.zip\", sent by me: not saved. The file is larger than 1 KiB") ||
		f.count("I could not use big.zip: The file is larger than 1 KiB") != 1 {
		posts, _ := f.got()
		t.Errorf("text %q, posted %+v", text, posts)
	}
}

// The size Slack gives for a file may not be that of the file it serves, as
// for some videos: the file is saved as it was served.
func TestAFileIsSavedWhateverSizeSlackGaveForIt(t *testing.T) {
	t.Parallel()
	for name, size := range map[string]int{"less": 4, "more": 40} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			f.withFile("F0001", "demo.mp4", "video bytes")
			f.info["F0001"] = f.slackFile("F0001", "demo.mp4", size, "/dl/F0001", "D0001", "")
			f.deliver(share("watch it", "F0001"), nil)
			if len(f.uploads) != 1 || !strings.HasSuffix(f.uploads[0], " video bytes") || f.count("I could not use") != 0 {
				posts, _ := f.got()
				t.Errorf("saved %q, posted %+v", f.uploads, posts)
			}
		})
	}
}

// A download that breaks off is not saved, also where what came is of the
// size Slack gave.
func TestADownloadThatBreaksOffIsNotSaved(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "demo.mp4", "video bytes")
	f.cut = "/dl/F0001"
	f.deliver(share("watch it", "F0001"), nil)
	if len(f.uploads) != 0 || f.count("I could not use demo.mp4: Slack did not hand it over.") != 1 {
		posts, _ := f.got()
		t.Errorf("saved %q, posted %+v", f.uploads, posts)
	}
}

// The bot token goes to Slack's own file host only: a file Slack says is
// elsewhere, over plain http, or that redirects elsewhere, is not fetched.
func TestOnlySlacksFileHostIsAsked(t *testing.T) {
	t.Parallel()
	var asked atomic.Int32
	elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { asked.Add(1) }))
	defer elsewhere.Close()
	for name, address := range map[string]string{
		"another host":   elsewhere.URL + "/dl/F0001",
		"plain http":     "http://files.slack.com/dl/F0001",
		"a user in it":   "https://alice@files.slack.com/dl/F0001",
		"a port":         "https://files.slack.com:8443/dl/F0001",
		"a lookalike":    "https://files.slack.com.example/dl/F0001",
		"not an address": "::",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			f.withFile("F0001", "a.txt", "text")
			f.info["F0001"] = fmt.Sprintf(`{"ok":true,"file":{"id":"F0001","name":"a.txt","size":4,"url_private_download":%q,"ims":["D0001"]}}`, address)
			f.deliver(share("read it", "F0001"), nil)
			if text, _, _ := f.question(t); len(f.uploads) != 0 || !strings.Contains(text, "\"a.txt\", sent by me: not saved") || f.count("I could not use a.txt") != 1 {
				t.Errorf("saved %q, text %q", f.uploads, text)
			}
		})
	}
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.redirects = map[string]string{"/dl/F0001": elsewhere.URL + "/dl/F0001"}
	delete(f.downloads, "/dl/F0001")
	f.deliver(share("read it", "F0001"), nil)
	if len(f.uploads) != 0 || f.count("I could not use a.txt") != 1 {
		t.Errorf("redirected: saved %q", f.uploads)
	}
	if n := asked.Load(); n != 0 {
		t.Errorf("asked elsewhere %d times", n)
	}
}

// A file Slack does not say is shared in the conversation it was found in
// is never fetched.
func TestAFileNotSharedHereIsNotFetched(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "a.txt", "text")
	f.info["F0001"] = f.slackFile("F0001", "a.txt", 4, "/dl/F0001", "D0999", "")
	f.deliver(share("read it", "F0001"), nil)
	if len(f.fetched) != 0 || f.count("I could not use F0001: Slack does not show it in this conversation.") != 1 {
		posts, _ := f.got()
		t.Fatalf("fetched %q, posted %+v", f.fetched, posts)
	}
}

// A download Slack fails for a while is tried again; one it keeps failing
// is told in one line, and the other files still go.
func TestAFailedDownloadStillDeliversTheRest(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.withFile("F0001", "lost.txt", "lost")
	f.withFile("F0002", "kept.txt", "kept")
	f.withFile("F0003", "late.txt", "late")
	f.failing["/dl/F0001"], f.failing["/dl/F0003"] = 100, 2
	f.deliver(share("read them", "F0001", "F0002", "F0003"), nil)
	text, files, _ := f.question(t)
	dir := "chat-uploads/" + f.ids[0] + "/"
	if !slices.Equal(files, []string{dir + "kept.txt", dir + "late.txt"}) || !strings.Contains(text, "- \"lost.txt\", sent by me: not saved. Slack did not hand it over.") {
		t.Fatalf("files %q, text %q", files, text)
	}
	if f.count("I could not use lost.txt: Slack did not hand it over.") != 1 {
		posts, _ := f.got()
		t.Errorf("posted %+v", posts)
	}
}

// Without the files:read scope Slack refuses to say what a file is: the
// person is told what the app needs.
func TestAFileWithoutTheScopeIsSaid(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	f.info = map[string]string{"F0001": `{"ok":false,"error":"missing_scope"}`}
	f.deliver(share("read it", "F0001"), nil)
	if f.count("I could not use F0001: The Slack app may not read files yet: it needs the files:read scope.") != 1 {
		posts, _ := f.got()
		t.Fatalf("posted %+v", posts)
	}
	if _, ran := f.got(); len(ran) != 1 {
		t.Errorf("the words did not run: %+v", ran)
	}
}

// Neither the bot token nor a file's address is logged when a file fails.
func TestAFileThatFailsLogsNoTokenOrAddress(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	f := newFixture(t, nil)
	f.withFile("F0001", "lost.txt", "lost")
	f.withFile("F0002", "away.txt", "away")
	f.info["F0002"] = `{"ok":true,"file":{"id":"F0002","name":"away.txt","size":4,"url_private_download":"https://evil.example/x?token=t","ims":["D0001"]}}`
	f.failing["/dl/F0001"] = 100
	f.deliver(share("read them", "F0001", "F0002"), nil)
	if got := logs.String(); strings.Contains(got, botToken) || strings.Contains(got, "/dl/") || strings.Contains(got, "evil.example") || !strings.Contains(got, "slack.file_unread") {
		t.Fatalf("logged %s", got)
	}
}

// No message of a known sender's is dropped in silence: one with nothing
// to read is answered, and the kinds a person writes all run.
func TestAMessageWithNothingToReadIsAnswered(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ body, says, runs string }{
		"nothing in it":       {dm("Ev0001", "T0001", "U0001", " ", nil), "Your message had no words or files I could read.", ""},
		"also in the channel": {dm("Ev0001", "T0001", "U0001", "hi", map[string]any{"subtype": "thread_broadcast"}), "Done.", "hi"},
		"a /me message":       {dm("Ev0001", "T0001", "U0001", "hi", map[string]any{"subtype": "me_message"}), "Done.", "hi"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, nil)
			f.deliver(tc.body, nil)
			posts, ran := f.got()
			if f.count(tc.says) != 1 || (tc.runs == "") != (len(ran) == 0) || len(ran) > 0 && ran[0].Text != tc.runs {
				t.Errorf("ran %+v, posted %+v", ran, posts)
			}
		})
	}
	f := inChannel(t)
	f.open, f.openAnswer = true, chat.Answer{Text: "I can help."}
	f.deliver(mentioned("U0001", "<@U0BOT>", nil), nil)
	if posts, ran := f.got(); len(ran) != 0 || len(f.openly) != 1 || !strings.HasPrefix(f.openly[0].Text, "I mentioned you without any words.") || f.count("I can help.") != 1 {
		t.Errorf("ran %+v, posted %+v", ran, posts)
	}
}

// An event whose work a gateway did not finish (it stopped) is answered
// by the next pass, once; one tried too often is answered with a request
// to send it again instead.
func TestAnUnfinishedEventIsAnsweredLater(t *testing.T) {
	t.Parallel()
	f := newFixture(t, nil)
	body := dm("Ev0001", "T0001", "U0001", "hi", nil)
	if _, _, err := f.db.SlackEvents().Take(ctx, "Ev0001", []byte(body), store.SlackTurn{}, f.now.Add(-time.Hour), time.Minute); err != nil {
		t.Fatal(err)
	}
	f.h.Resume(ctx)
	f.h.Wait()
	f.h.Resume(ctx)
	f.h.Wait()
	if _, ran := f.got(); len(ran) != 1 || ran[0].Text != "hi" || !f.posted("1700000000.000100", "Done.") {
		posts, _ := f.got()
		t.Fatalf("ran %+v, posted %+v", ran, posts)
	}
	// A delivered event is done once answered: no pass runs it again.
	f.deliver(dm("Ev0002", "T0001", "U0001", "again", nil), nil)
	f.now = f.now.Add(time.Hour)
	f.h.Resume(ctx)
	f.h.Wait()
	if _, ran := f.got(); len(ran) != 2 {
		t.Fatalf("ran %+v", ran)
	}

	f = newFixture(t, nil)
	ev := f.db.SlackEvents()
	if _, _, err := ev.Take(ctx, "Ev0001", []byte(body), store.SlackTurn{}, f.now.Add(-time.Hour), time.Minute); err != nil {
		t.Fatal(err)
	}
	for i := range 2 {
		if _, err := ev.Claim(ctx, f.now.Add(time.Duration(5*i-50)*time.Minute), time.Minute, 10); err != nil {
			t.Fatal(err)
		}
	}
	f.h.Resume(ctx)
	f.h.Wait()
	if _, ran := f.got(); len(ran) != 0 || f.count("I could not finish answering this message. Send it again.") != 1 {
		posts, _ := f.got()
		t.Fatalf("ran %+v, posted %+v", ran, posts)
	}
}
