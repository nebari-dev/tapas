package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humago"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/storage"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// UploadsDir is the folder of the home that holds each conversation's
// uploads, one folder per conversation id.
const UploadsDir = chatbridge.UploadsDir

// textWait is the longest an upload waits for the chat app to read the
// text of a document: the bridge's own limit and some.
const textWait = 75 * time.Second

// MaxFiles is the most files one message may list: ten attached in the
// composer, each with the text read from it.
const MaxFiles = 20

// DefaultUploadLimit is the most one uploaded file may be when the
// platform config does not say (chat.uploadBytes).
const DefaultUploadLimit = 25 << 20

// maxNameBytes is the longest name an upload is saved under.
const maxNameBytes = 200

// filesHeading starts the list of files after a message's text: what the
// composer has always sent, and what pi reads.
const filesHeading = "\n\nFiles in my home folder:\n"

// Homes opens a file of a person's home, writes their uploads into it and
// deletes a
// conversation's; files.Lister, through the gateway's listing cache,
// implements it.
type Homes interface {
	Open(ctx context.Context, userID, path string) (io.ReadCloser, files.FileInfo, error)
	Put(ctx context.Context, userID, dir, name string, body io.Reader, limit int64) (string, error)
	RemoveFolder(ctx context.Context, userID, path string) error
}

// ChatUpload is a file an upload saved.
type ChatUpload struct {
	Path string `json:"path" doc:"Where the file is, relative to your home folder: name it in a message's files"`
	Name string `json:"name" doc:"The name it was saved under: the one sent, made safe, with a number added when it was taken"`
	Size int64  `json:"size"`
	// The text of a PDF, DOCX or XLSX, read by the chat app.
	Text          string `json:"text,omitempty" doc:"For a PDF, DOCX or XLSX: where its text was saved as Markdown, beside it. Send this path in the message's files too, so pi reads the text."`
	TextTruncated bool   `json:"textTruncated,omitempty" doc:"The text was longer than 4 MiB: the saved text is its start"`
	TextError     string `json:"textError,omitempty" doc:"For a PDF, DOCX or XLSX whose text was not read: why. The file itself was saved."`
}

type uploadInput struct {
	ID   string `path:"id" pattern:"^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$" doc:"The conversation's id: a UUID in lower case. It need not have a message yet."`
	Name string `query:"name" maxLength:"1024" doc:"The file's name on your computer. Only its last part is kept, without leading dots or control characters."`

	// body is the request body, read as it arrives (Resolve); length is its
	// Content-Length, -1 when unknown; conn sets its read deadline.
	body   io.Reader
	length int64
	conn   *http.ResponseController
}

// Resolve keeps the request body for the handler to stream, instead of
// huma reading it all into memory first.
func (in *uploadInput) Resolve(hc huma.Context) []error {
	r, w := humago.Unwrap(hc)
	in.body, in.length, in.conn = r.Body, r.ContentLength, http.NewResponseController(w)
	return nil
}

type uploadOutput struct {
	Status int
	Body   ChatUpload
}

func (a *API) registerUploads(api huma.API, tags []string) {
	huma.Register(api, huma.Operation{
		OperationID: "uploadChatFile", Method: http.MethodPut, Path: Route + "/conversations/{id}/uploads",
		Summary: "Upload a file for a conversation", Tags: tags, DefaultStatus: http.StatusCreated,
		Description: "Saves the body as a new file in chat-uploads/{id}/ of your home folder, and answers where. " +
			"Send its path in the files of a message: pi opens it there. Nothing is replaced: a taken name gets a number. " +
			"The body must say its size (Content-Length) and be at most the platform's limit (413); a home that has no room " +
			"for it is refused (507). Deleting the conversation deletes its uploads.",
		RequestBody: &huma.RequestBody{Required: true, Content: map[string]*huma.MediaType{
			"application/octet-stream": {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}},
		}},
		Errors: []int{http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusLengthRequired,
			http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity, http.StatusInsufficientStorage, http.StatusServiceUnavailable},
	}, a.upload)
}

// uploadLimit is the most one upload may be.
func (a *API) uploadLimit() int64 {
	if a.UploadLimit > 0 {
		return a.UploadLimit
	}
	return DefaultUploadLimit
}

// home is the namespace of the caller's home, refusing a caller who may not
// have one: only members get a home.
func (a *API) home(ctx context.Context) (string, error) {
	p := authn.User(ctx)
	if d := authz.Decide(p, authz.RolesOf(p, a.Roles), authz.ActCreateApp, authz.Object{}); !d.Allowed {
		return "", problem.New(http.StatusForbidden, reasons.Msg(d.Code))
	}
	if a.Homes == nil || a.Namespaces == nil {
		return "", problem.Unavailable()
	}
	ns, err := a.Namespaces.For(p, "")
	if err != nil {
		return "", problem.Team(err)
	}
	return ns, nil
}

func (a *API) upload(ctx context.Context, in *uploadInput) (*uploadOutput, error) {
	if err := a.refuse(ctx); err != nil {
		return nil, err
	}
	if a.UploadReadTimeout > 0 {
		// Where the connection cannot say (a test recorder), nothing changes.
		_ = in.conn.SetReadDeadline(time.Now().Add(a.UploadReadTimeout))
	}
	out, err := a.save(ctx, in.ID, in.Name, in.length, in.body)
	if err != nil {
		return nil, err
	}
	return &uploadOutput{Status: http.StatusCreated, Body: out}, nil
}

// Upload saves body, size bytes, as a new file called name in the uploads
// of the caller's conversation id, as PUT .../uploads does: the same
// checks, limits, audit and reading of a document's text. body is not
// read when the file is refused before it is written (too large, or no
// room in the home). A home that is not open yet is waited for.
func (a *API) Upload(ctx context.Context, id, name string, size int64, body io.Reader) (ChatUpload, error) {
	if err := a.refuse(ctx); err != nil {
		return ChatUpload{}, err
	}
	if !chatbridge.ValidID(id) {
		return ChatUpload{}, problem.New(http.StatusNotFound, reasons.Msg(reasons.MsgChatNotFound))
	}
	return onceOpen(ctx, func() (ChatUpload, error) { return a.save(ctx, id, name, size, body) })
}

// homeWait is the longest a home is waited for, and homeRetry how often it
// is tried.
const (
	homeWait  = time.Minute
	homeRetry = time.Second
)

// onceOpen is what do answers once the home it needs is open. The file pod
// of a home nobody used for a while is started by the first call, which is
// refused (HomeStarting) before anything is read or written; a browser
// tries again by itself, a caller in this process gets this instead. A home
// that stays closed is an error of its own: nobody is to be told to wait.
func onceOpen[T any](ctx context.Context, do func() (T, error)) (T, error) {
	ctx, cancel := context.WithTimeout(ctx, homeWait)
	defer cancel()
	for {
		out, err := do()
		var d *problem.Details
		if !errors.As(err, &d) || d.Reason != string(reasons.HomeStarting) {
			return out, err
		}
		select {
		case <-ctx.Done():
			return out, fmt.Errorf("the home did not open: %w", ctx.Err())
		case <-time.After(homeRetry):
		}
	}
}

// OpenFile opens the file rel of the caller's home, as GET /api/files/raw
// does, and says its size. The read is audited. A home that is not open yet
// is waited for.
func (a *API) OpenFile(ctx context.Context, rel string) (io.ReadCloser, int64, error) {
	if ctx.Value(channelKey{}) != nil {
		return a.openChannelFile(ctx, rel)
	}
	type opened struct {
		io.ReadCloser
		size int64
	}
	f, err := onceOpen(ctx, func() (opened, error) {
		body, size, err := a.openFile(ctx, rel)
		return opened{body, size}, err
	})
	return f.ReadCloser, f.size, err
}

func (a *API) openFile(ctx context.Context, rel string) (io.ReadCloser, int64, error) {
	ns, err := a.home(ctx)
	if err != nil {
		return nil, 0, err
	}
	user := authn.User(ctx).ID
	body, info, err := a.Homes.Open(files.WithNamespace(ctx, ns), user, rel)
	if errors.Is(err, files.ErrTooLarge) {
		return nil, 0, problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgOutputTooLarge))
	}
	if err != nil {
		return nil, 0, storage.HomeError(err, user, "open home file", rel, reasons.MsgFileNotFound, reasons.MsgServerError)
	}
	a.audit(ctx, "file.read", "", ns, info.Size)
	return body, info.Size, nil
}

// save writes body, length bytes (-1 when unknown, which is refused), as a
// file called rawName in the uploads of conversation id in the caller's
// home, and reads its text when it is a document.
func (a *API) save(ctx context.Context, id, rawName string, length int64, body io.Reader) (ChatUpload, error) {
	ns, err := a.home(ctx)
	if err != nil {
		return ChatUpload{}, err
	}
	limit := a.uploadLimit()
	tooLarge := problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgChatUploadTooLarge, byteSize(limit)))
	switch {
	case length < 0:
		return ChatUpload{}, problem.New(http.StatusLengthRequired, reasons.Msg(reasons.MsgChatUploadNoLength))
	case length > limit:
		return ChatUpload{}, tooLarge
	}
	who := authn.User(ctx)
	ctx = files.WithNamespace(ctx, ns)
	if a.full(ctx, ns, who.ID, length) {
		return ChatUpload{}, problem.New(http.StatusInsufficientStorage, reasons.Msg(reasons.MsgChatUploadHomeFull))
	}
	dir := UploadsDir + "/" + id
	name := safeName(rawName)
	got, err := a.Homes.Put(ctx, who.ID, dir, name, body, limit)
	switch {
	case errors.Is(err, files.ErrTooLarge):
		return ChatUpload{}, tooLarge
	case errors.Is(err, files.ErrNoSpace):
		return ChatUpload{}, problem.New(http.StatusInsufficientStorage, reasons.Msg(reasons.MsgChatUploadHomeFull))
	case errors.Is(err, files.ErrNotFound):
		return ChatUpload{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgChatUploadFolderBad))
	case errors.Is(err, files.ErrExists):
		return ChatUpload{}, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgFileExists))
	case errors.Is(err, files.ErrHomeStarting), errors.Is(err, files.ErrHomeBusy), errors.Is(err, files.ErrHomeConflict):
		return ChatUpload{}, storage.HomeError(err, who.ID, "", "", reasons.MsgFolderNotFound, reasons.MsgServerError)
	case err != nil:
		// The home's words may name the file: they are left out.
		a.Log.Error("save a chat upload", "user", who.ID, "conversation", id, "err", redact(err, name))
		return ChatUpload{}, problem.New(http.StatusInternalServerError, reasons.Msg(reasons.MsgServerError))
	}
	a.audit(ctx, "file.upload", id, ns, length)
	out := ChatUpload{Path: dir + "/" + got, Name: got, Size: length}
	if chatbridge.Extractable(got) {
		a.readText(ctx, &out)
	}
	return out, nil
}

// readText has the caller's chat app read the text of upload u and save it
// beside it, and says in u where, or why not. The upload stands either way.
func (a *API) readText(ctx context.Context, u *ChatUpload) {
	t, err := a.chatApp(ctx)
	if err != nil {
		u.TextError = reasons.Msg(reasons.MsgChatTextNotRead)
		return
	}
	ctx, cancel := context.WithTimeout(ctx, textWait)
	defer cancel()
	body, _ := json.Marshal(chatbridge.ExtractBody{Path: u.Path})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/v1/extract", bytes.NewReader(body))
	if err != nil {
		u.TextError = reasons.Msg(reasons.MsgChatTextNotRead)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.Client.Do(req)
	if err != nil {
		a.Log.Warn("chat app did not read a document", "app", t.app.ID, "error", err)
		u.TextError = reasons.Msg(reasons.MsgChatTextNotRead)
		return
	}
	defer resp.Body.Close()
	limited := io.LimitReader(resp.Body, 64<<10)
	if resp.StatusCode == http.StatusOK {
		var r chatbridge.ExtractResult
		if json.NewDecoder(limited).Decode(&r) == nil && r.Text != "" {
			u.Text, u.TextTruncated = r.Text, r.Truncated
			return
		}
		u.TextError = reasons.Msg(reasons.MsgChatTextNotRead)
		return
	}
	var e chatbridge.Error
	_ = json.NewDecoder(limited).Decode(&e)
	switch {
	case e.Code == chatbridge.CodeUnreadable && e.Error != "":
		// The bridge's own words: why this file's text could not be read.
		u.TextError = e.Error
	case e.Code == "" && (resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed):
		// A chat app started before Tapas read documents has no such route.
		u.TextError = reasons.Msg(reasons.MsgChatTextAppOutdated)
	default:
		a.Log.Warn("chat app did not read a document", "app", t.app.ID, "status", resp.StatusCode, "code", e.Code)
		u.TextError = reasons.Msg(reasons.MsgChatTextNotRead)
	}
}

// full reports whether the caller's home is held to its size and has no
// room for size more bytes. Where that cannot be read now (the file pod
// starts), the write finds out instead.
func (a *API) full(ctx context.Context, ns, owner string, size int64) bool {
	if a.Usage == nil {
		return false
	}
	h, err := a.DB.Homes().ByOwner(ctx, ns, owner)
	if err != nil || !h.Status.SizeEnforced {
		return false
	}
	u, err := a.Usage.Usage(ctx, owner, true)
	return err == nil && u.Enforced && u.Total > 0 && u.Used+size > u.Total
}

// audit records the upload of size bytes to a conversation: the file's name
// and its folder are not recorded, the conversation's ID is.
func (a *API) audit(ctx context.Context, action, conversation, ns string, size int64) {
	who, via := store.ActorStrings(authn.Actor(ctx))
	detail, _ := json.Marshal(map[string]int64{"bytes": size})
	err := a.DB.Audit().Append(ctx, store.AuditEvent{
		Actor: who, Via: via, Action: action, ObjectKind: "file", ObjectID: conversation,
		ObjectNamespace: ns, ObjectOwner: who, Allowed: true, Detail: detail,
	})
	if err != nil {
		a.Log.Error("audit a chat file", "action", action, "user", who, "err", err)
	}
}

// removeUploads deletes the uploads of conversation id from owner's home in
// namespace ns, in the background: the conversation is gone already, and
// the file pod may have to start, or the home be held by a restore or a
// move. It tries for a minute. The file pod starts even when the
// conversation has no uploads: only the home says whether it has.
func (a *API) removeUploads(owner, ns, id string) {
	if a.Homes == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(files.WithNamespace(context.Background(), ns), time.Minute)
		defer cancel()
		for {
			err := a.Homes.RemoveFolder(ctx, owner, UploadsDir+"/"+id)
			if err == nil {
				return
			}
			if !errors.Is(err, files.ErrHomeStarting) && !errors.Is(err, files.ErrHomeBusy) {
				a.Log.Warn("delete a conversation's uploads", "user", owner, "conversation", id, "err", err)
				return
			}
			select {
			case <-ctx.Done():
				a.Log.Warn("delete a conversation's uploads", "user", owner, "conversation", id, "err", ctx.Err())
				return
			case <-time.After(2 * time.Second):
			}
		}
	}()
}

// safeName is the name an upload called raw is saved under: its last part
// (after a slash or a backslash), without control or formatting characters
// (a line break would end the message's list of files; a right-to-left
// mark could disguise the extension) and without leading dots or spaces,
// so it is not hidden. At most maxNameBytes, cut before the extension.
// "file" when nothing is left.
func safeName(raw string) string {
	raw = strings.ReplaceAll(raw, `\`, "/")
	raw = raw[strings.LastIndex(raw, "/")+1:]
	raw = strings.Map(func(r rune) rune {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, raw)
	name := strings.TrimSpace(strings.TrimLeft(strings.TrimSpace(raw), ". "))
	if len(name) > maxNameBytes {
		ext := path.Ext(name)
		if len(ext) > 16 {
			ext = ""
		}
		base := strings.TrimSuffix(name, ext)
		cut := maxNameBytes - len(ext)
		for cut > 0 && !utf8.RuneStart(base[cut]) {
			cut--
		}
		name = base[:cut] + ext
	}
	if name == "" {
		return "file"
	}
	return name
}

// redact is err's text with the name's stem left out.
func redact(err error, name string) string {
	stem := strings.TrimSuffix(name, path.Ext(name))
	if stem == "" {
		return err.Error()
	}
	return strings.ReplaceAll(err.Error(), stem, "…")
}

// byteSize is n bytes for a person: whole MiB when it is, bytes otherwise.
func byteSize(n int64) string {
	if n >= 1<<20 && n%(1<<20) == 0 {
		return strconv.FormatInt(n>>20, 10) + " MiB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

// checkFiles refuses a message's files unless each is a clean path inside
// the home, on one line.
func checkFiles(list []string) error {
	for i, p := range list {
		clean, err := files.CleanPath(p)
		if err != nil || clean != p || p == "" || strings.ContainsFunc(p, unicode.IsControl) {
			return problem.FieldError(fmt.Sprintf("files[%d]", i), reasons.MsgChatFileInvalid)
		}
	}
	return nil
}

// imageExts are the files a message may show the model as images, by name;
// the chat app checks the bytes.
var imageExts = []string{".png", ".jpg", ".jpeg", ".gif", ".webp"}

// IsImage reports whether the file p is one a message may show the model,
// by its name.
func IsImage(p string) bool { return slices.Contains(imageExts, strings.ToLower(path.Ext(p))) }

// checkImages refuses images that are not among the message's files, or not
// images by their name.
func checkImages(list, images []string) error {
	if len(images) > chatbridge.MaxImages {
		return problem.FieldError("images", reasons.MsgChatImageInvalid)
	}
	for i, p := range images {
		if !slices.Contains(list, p) || !IsImage(p) {
			return problem.FieldError(fmt.Sprintf("images[%d]", i), reasons.MsgChatImageInvalid)
		}
	}
	return nil
}

// withFiles is the message pi gets: the text, then the list of its files
// by their place in the home folder.
func withFiles(text string, list []string) string {
	if len(list) == 0 {
		return text
	}
	return text + filesHeading + "- " + strings.Join(list, "\n- ")
}

// splitFiles takes the list of files off the end of a message the person
// sent (withFiles), and returns the text without it and the files' paths.
// Text that does not end in such a list is returned as it is.
func splitFiles(text string) (string, []string) {
	at := strings.LastIndex(text, filesHeading)
	if at < 0 {
		return text, nil
	}
	var list []string
	for line := range strings.SplitSeq(text[at+len(filesHeading):], "\n") {
		p, ok := strings.CutPrefix(line, "- ")
		if !ok || checkFiles([]string{p}) != nil {
			return text, nil
		}
		list = append(list, p)
	}
	return text[:at], list
}

// fileParts is the person's text parts with the list of files at their
// end shown as file parts (the AI SDK's FileUIPart): its name, a media type
// from its extension, and the address that opens it from the home.
func fileParts(parts []map[string]any) []map[string]any {
	out := make([]map[string]any, 0, len(parts))
	for _, p := range parts {
		text, _ := p["text"].(string)
		if p["type"] != "text" {
			out = append(out, p)
			continue
		}
		rest, list := splitFiles(text)
		if list == nil {
			out = append(out, p)
			continue
		}
		out = append(out, map[string]any{"type": "text", "text": rest})
		for _, f := range list {
			out = append(out, map[string]any{
				"type": "file", "filename": path.Base(f), "mediaType": mediaType(f),
				"url": "/api/files/raw?" + url.Values{"path": {f}}.Encode(),
			})
		}
	}
	return out
}

// mediaTypes names the files people most often send; others are
// application/octet-stream. The system's own table is not used: it differs
// between machines.
var mediaTypes = map[string]string{
	".csv": "text/csv", ".md": "text/markdown", ".txt": "text/plain", ".json": "application/json",
	".html": "text/html", ".xml": "application/xml", ".yaml": "application/yaml", ".yml": "application/yaml",
	".py": "text/x-python", ".ipynb": "application/x-ipynb+json", ".pdf": "application/pdf",
	".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp", ".svg": "image/svg+xml",
	".docx": "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".pptx": "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".zip":  "application/zip",
}

func mediaType(p string) string {
	if t, ok := mediaTypes[strings.ToLower(path.Ext(p))]; ok {
		return t
	}
	return "application/octet-stream"
}
