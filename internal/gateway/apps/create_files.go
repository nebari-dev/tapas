package apps

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nebari-dev/javo/internal/actions"
	"github.com/nebari-dev/javo/internal/files"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/gateway/templates"
	"github.com/nebari-dev/javo/internal/homepath"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// The params of the files a create-app plan carries: the files themselves
// (path in the app's folder to text, and to base64 for binary content) and,
// pinned when planned, the folder of the home they go to and their digest.
const (
	createFiles       = "files"
	createFilesBase64 = "filesBase64"
	createFolder      = "folder"
	createFilesDigest = "filesDigest"
	createFileList    = "fileList"
)

// appFiles are the files of a create-app plan: each one's content by its
// path in the app's folder, and which of them came as base64.
type appFiles struct {
	data   map[string][]byte
	binary map[string]bool
}

// filesFolder is the folder of the home that the files of the app named
// name (its short name) go to. It must not exist yet.
func filesFolder(name string) string { return "deploys/" + name }

// parseFiles reads the params files and filesBase64 of a create-app plan
// whose files go to folder; nil when it has none. Every path must be a
// plain relative path inside folder, given once, and not also a folder of
// another file.
func parseFiles(params map[string]string, folder string) (*appFiles, error) {
	if params[createFiles] == "" && params[createFilesBase64] == "" {
		return nil, nil
	}
	var given storedFiles
	for param, m := range map[string]*map[string]string{createFiles: &given.Files, createFilesBase64: &given.FilesBase64} {
		if raw := params[param]; raw != "" {
			if err := json.Unmarshal([]byte(raw), m); err != nil || *m == nil {
				return nil, problem.FieldError(param, reasons.MsgCreateAppFilesInvalid)
			}
		}
	}
	return given.check(folder)
}

// check is parseFiles of files already read.
func (given *storedFiles) check(folder string) (*appFiles, error) {
	fs := &appFiles{data: map[string][]byte{}, binary: map[string]bool{}}
	// from is the param each path came in, by the path in lower case.
	from := map[string]string{}
	for _, param := range []string{createFiles, createFilesBase64} {
		m := given.Files
		if param == createFilesBase64 {
			m = given.FilesBase64
		}
		for _, p := range slices.Sorted(maps.Keys(m)) {
			// Two names that differ only by case are one file on a disk
			// that ignores case.
			if _, seen := from[strings.ToLower(p)]; seen || !filePathOK(folder, p) {
				return nil, problem.FieldError(param, reasons.MsgCreateAppFilePath, p)
			}
			from[strings.ToLower(p)] = param
			b := []byte(m[p])
			if param == createFilesBase64 {
				var err error
				if b, err = base64.StdEncoding.Strict().DecodeString(m[p]); err != nil {
					return nil, problem.FieldError(param, reasons.MsgCreateAppFileNotBase64, p)
				}
				// Text sent as base64 is text: the card shows it.
				fs.binary[p] = !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0
			}
			fs.data[p] = b
		}
	}
	if len(fs.data) == 0 {
		return nil, problem.FieldError(createFiles, reasons.MsgCreateAppFilesInvalid)
	}
	for _, p := range fs.paths() {
		for dir := path.Dir(p); dir != "."; dir = path.Dir(dir) {
			if _, ok := fs.data[dir]; ok {
				return nil, problem.FieldError(from[strings.ToLower(p)], reasons.MsgCreateAppFilePath, p)
			}
		}
	}
	return fs, nil
}

// maxName is the longest name of a file or folder most file systems take,
// in bytes.
const maxName = 255

// filePathOK is whether p names a file inside folder: relative, already
// clean (no ., .. or empty parts), with no backslash, no character a home
// path may not hold nor one that draws nothing or turns the text around,
// no name longer than maxName, and not too deep.
func filePathOK(folder, p string) bool {
	parts := strings.Split(p, "/")
	if p == "" || p == "." || strings.HasPrefix(p, "/") || path.Clean(p) != p || strings.Contains(p, `\`) ||
		slices.Contains(parts, "..") || homepath.Check(p) != nil || strings.ContainsFunc(p, func(r rune) bool { return unicode.Is(unicode.Cf, r) }) ||
		slices.ContainsFunc(parts, func(s string) bool { return len(s) > maxName }) {
		return false
	}
	_, err := files.CleanPath(path.Join(folder, p))
	return err == nil
}

func (fs *appFiles) paths() []string { return slices.Sorted(maps.Keys(fs.data)) }

// within refuses more files, or more bytes of them, than a folder upload
// (PUT /api/files/archive) may write: limits are api.limits'.
func (fs *appFiles) within(limits files.UploadLimits) error {
	if len(fs.data) > limits.Entries {
		return problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgUploadTooManyFiles, limits.Entries))
	}
	var n int64
	for _, b := range fs.data {
		n += int64(len(b))
	}
	if n > limits.Bytes {
		return problem.New(http.StatusRequestEntityTooLarge, reasons.Msg(reasons.MsgUploadTooLarge, reasons.Bytes(limits.Bytes)))
	}
	return nil
}

// entry is the path of the file the app opens: file when given, which must
// be one of fs, else the only one of fs the template opens (by exts).
func (fs *appFiles) entry(file string, exts []string) (string, error) {
	if file != "" {
		if _, ok := fs.data[file]; !ok {
			return "", problem.FieldError(createFile, reasons.MsgCreateAppEntryUnknown, file)
		}
		return file, nil
	}
	var opens []string
	for _, p := range fs.paths() {
		if templates.OpensFile(p, exts) {
			opens = append(opens, p)
		}
	}
	if len(opens) != 1 {
		return "", problem.FieldError(createFile, reasons.MsgCreateAppEntryNeeded)
	}
	return opens[0], nil
}

// listedFile is one file as a plan lists it (param fileList): the content
// is kept apart (content) and read on its own.
type listedFile struct {
	Path string `json:"path"`
	Size int    `json:"size"`
	Text bool   `json:"text"`
}

// pin sets the params that pin fs, going to folder, in a plan: the folder,
// the list of files (path, size, text or not) and the digest of all of it.
// The content is not a param: plans are listed whole, so it is kept apart.
func (fs *appFiles) pin(params map[string]string, folder string) {
	list := make([]listedFile, 0, len(fs.data))
	for _, p := range fs.paths() {
		list = append(list, listedFile{Path: p, Size: len(fs.data[p]), Text: !fs.binary[p]})
	}
	params[createFolder], params[createFileList], params[createFilesDigest] = folder, jsonText(list), fs.digest(folder)
}

// storedFiles is the content of a plan's files as Tapas keeps it apart from
// the plan (store.Plans.PutFiles): params files and filesBase64, each as a
// JSON object; text sent as base64 is in files.
type storedFiles struct {
	Files       map[string]string `json:"files,omitempty"`
	FilesBase64 map[string]string `json:"filesBase64,omitempty"`
}

// content is fs as Tapas keeps it.
func (fs *appFiles) content() string {
	var out storedFiles
	for p, b := range fs.data {
		if fs.binary[p] {
			if out.FilesBase64 == nil {
				out.FilesBase64 = map[string]string{}
			}
			out.FilesBase64[p] = base64.StdEncoding.EncodeToString(b)
		} else {
			if out.Files == nil {
				out.Files = map[string]string{}
			}
			out.Files[p] = string(b)
		}
	}
	return jsonText(out)
}

// readStored reads content as content wrote it, with the checks of
// parseFiles for the files going to folder.
func readStored(content, folder string) (*appFiles, error) {
	var s storedFiles
	if err := json.Unmarshal([]byte(content), &s); err != nil {
		return nil, err
	}
	return s.check(folder)
}

// jsonText is v as JSON, map keys sorted, with <, > and & as they are:
// escaping them would make a page up to six times as long.
func jsonText(v any) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
	return strings.TrimSuffix(b.String(), "\n")
}

// digest names fs and the folder they go to, so a plan approved with other
// files or another folder than it pinned is refused.
func (fs *appFiles) digest(folder string) string {
	var binary []string
	for _, p := range fs.paths() {
		if fs.binary[p] {
			binary = append(binary, p)
		}
	}
	b, _ := json.Marshal(map[string]any{"folder": folder, "files": fs.data, "binary": binary})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// words lists fs for the card and the agent: each path and its size, by
// path.
func (fs *appFiles) words() string {
	out := make([]string, 0, len(fs.data))
	for _, p := range fs.paths() {
		out = append(out, fmt.Sprintf("%s (%s)", p, reasons.Bytes(int64(len(fs.data[p])))))
	}
	return strings.Join(out, ", ")
}

// archive is fs as a gzipped tar of plain files, as PUT /api/files/archive
// takes it.
func (fs *appFiles) archive() (*bytes.Buffer, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, p := range fs.paths() {
		b := fs.data[p]
		if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: p, Mode: 0o644, Size: int64(len(b))}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(b); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return &buf, zw.Close()
}

// storedFilesOf is the files kept for the create-app plan stored as id
// whose proposal is p, checked against what p pinned (the folder and the
// digest); ok false for a plan with no files, a problem for files that are
// gone or differ from what was pinned.
func (s *Workspaces) storedFilesOf(ctx context.Context, id string, p actions.Proposal) (fs *appFiles, ok bool, err error) {
	pinned := p.Params[createFilesDigest]
	if p.Action != actions.CreateApp || pinned == "" {
		return nil, false, nil
	}
	changed := problem.New(http.StatusConflict, reasons.Msg(reasons.MsgCreateAppFilesChanged))
	digest, content, err := s.db.Plans().Files(ctx, id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, false, changed
	case err != nil:
		return nil, false, problem.Internal("read the plan's files", err)
	}
	folder := p.Params[createFolder]
	fs, err = readStored(content, folder)
	if err != nil || digest != pinned || folder != filesFolder(p.Target) || fs.digest(folder) != pinned {
		return nil, false, changed
	}
	return fs, true, nil
}

// planFileText is the text of the file at path of the create-app plan
// stored as id whose proposal is p; ok false when it has no such text file.
func (s *Workspaces) planFileText(ctx context.Context, id string, p actions.Proposal, path string) (string, bool, error) {
	fs, ok, err := s.storedFilesOf(ctx, id, p)
	if err != nil || !ok {
		return "", false, err
	}
	b, ok := fs.data[path]
	if !ok || fs.binary[path] {
		return "", false, nil
	}
	return string(b), true, nil
}

// folderTaken is whether owner's home in namespace ns lists something at
// folder. A home that cannot say now (its file pod is starting) is taken
// to have nothing there: writing the files refuses a folder that exists.
func (s *Workspaces) folderTaken(ctx context.Context, ns, owner, folder string) bool {
	_, err := s.homes.List(files.WithNamespace(ctx, ns), owner, folder)
	return err == nil
}

// filesKept is the error of a create that failed with err after the app's
// files were written to folder: the same status, saying where they are.
func filesKept(folder string, err error) error {
	status, why := http.StatusInternalServerError, err.Error()
	if d := detailsOf(err); d != nil {
		status = d.Status
		if len(d.Errors) > 0 {
			why = d.Errors[0].Message
		}
	}
	return problem.New(status, reasons.Msg(reasons.MsgCreateAppFilesKept, folder, why))
}

// detailsOf is the problem err is; nil for another error.
func detailsOf(err error) *problem.Details {
	var d *problem.Details
	if errors.As(err, &d) {
		return d
	}
	var taken nameTaken
	if errors.As(err, &taken) {
		return taken.Details
	}
	return nil
}
