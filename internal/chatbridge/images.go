package chatbridge

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Images of a message (SendBody.Images).
const (
	// MaxImages is the most images one message may send pi.
	MaxImages = 4
	// MaxImageBytes is the largest image file a message may send.
	MaxImageBytes = 5 << 20
	// MaxImageEncoded is the most one image takes in a conversation, base64
	// encoded: pi resizes each to it on a model that takes images
	// (inputLimits.images.resize.maxBytes in pod/files/agents/pi-setup.mjs).
	MaxImageEncoded = 1 << 20
	// requestHeadroom is what a request to the model holds besides the
	// conversation: pi's system prompt and its tools.
	requestHeadroom = 512 << 10
)

// imageTypes are the image types a model takes, as the bytes say.
var imageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// promptImage is an image of pi's prompt command (pi 1.4.0 rpc-commands.md).
type promptImage struct {
	Type     string `json:"type"`
	Data     string `json:"data"`
	MimeType string `json:"mimeType"`
}

// imageError is why a message's images were refused, as the bridge answers.
type imageError struct {
	status    int
	code, msg string
}

func (e *imageError) Error() string { return e.msg }

// readImages reads the images paths name, relative to home, for pi. A path
// must stay in home, not through a link, and name an image file of at most
// MaxImageBytes. Each is read from its own folder (openFolder): the chat
// app's lock keeps the home itself closed.
func readImages(home string, paths []string) ([]promptImage, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > MaxImages {
		return nil, &imageError{http.StatusBadRequest, CodeBadRequest, "A message may send at most 4 images."}
	}
	invalid := &imageError{http.StatusBadRequest, CodeImageInvalid, "Each image must be a PNG, JPEG, GIF or WebP file in your home folder."}
	if home == "" {
		return nil, invalid
	}
	out := make([]promptImage, 0, len(paths))
	for _, p := range paths {
		if p == "" || !filepath.IsLocal(p) || path.Clean(filepath.ToSlash(p)) != filepath.ToSlash(p) {
			return nil, invalid
		}
		data, err := readFrom(home, filepath.ToSlash(p))
		if err != nil {
			return nil, err
		}
		mime := http.DetectContentType(data)
		if !slices.Contains(imageTypes, mime) {
			return nil, invalid
		}
		out = append(out, promptImage{Type: "image", Data: base64.StdEncoding.EncodeToString(data), MimeType: mime})
	}
	return out, nil
}

// readFrom reads image p of home from its own folder, not through a link:
// the file a message names is the one sent.
func readFrom(home, p string) ([]byte, error) {
	root, name, err := openFolder(home, p)
	if err != nil {
		return nil, &imageError{http.StatusBadRequest, CodeImageInvalid, "Each image must be a PNG, JPEG, GIF or WebP file in your home folder."}
	}
	defer root.Close()
	if fi, err := root.Lstat(name); err != nil || !fi.Mode().IsRegular() {
		return nil, &imageError{http.StatusBadRequest, CodeImageInvalid, "Each image must be a PNG, JPEG, GIF or WebP file in your home folder."}
	}
	return readImage(root, name)
}

func readImage(root *os.Root, p string) ([]byte, error) {
	f, err := root.Open(p)
	if err != nil {
		return nil, &imageError{http.StatusBadRequest, CodeImageInvalid, "Each image must be a PNG, JPEG, GIF or WebP file in your home folder."}
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, MaxImageBytes+1))
	switch {
	case err != nil:
		return nil, &imageError{http.StatusBadRequest, CodeImageInvalid, "An image could not be read."}
	case len(data) > MaxImageBytes:
		return nil, &imageError{http.StatusRequestEntityTooLarge, CodeImageTooLarge, "An image is larger than 5 MiB, the most one image may be."}
	}
	return data, nil
}

// encodedSize is the most images take in the conversation once pi has
// them: their base64, or MaxImageEncoded each, which pi resizes them to.
func encodedSize(images []promptImage) int64 {
	var n int64
	for _, im := range images {
		n += min(int64(len(im.Data)), MaxImageEncoded)
	}
	return n
}

// takesImages reports whether the model pi answers with now takes images.
func (b *Bridge) takesImages(ctx context.Context, c *conv) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, b.cfg.Wait)
	defer cancel()
	var st struct {
		Model *struct {
			Input []string `json:"input"`
		} `json:"model"`
	}
	resp, err := c.pi.request(ctx, map[string]any{"type": "get_state"})
	if err != nil {
		return false, err
	}
	if !resp.Success || json.Unmarshal(resp.Data, &st) != nil {
		return false, errors.New("pi did not say its model")
	}
	return st.Model != nil && slices.Contains(st.Model.Input, "image"), nil
}

// imageHint is a line pi adds to a prompt's text for its images (pi 1.4.0
// utils/image-process.js): "[Image: original ...]", "[Image omitted: ...]",
// "[Image converted from ... to ...]".
var imageHint = regexp.MustCompile(`^\[Image( |:)[^\n]*\]$`)

// withoutImageHints is a prompt's text without the lines pi added to its
// end for the prompt's images, so the text is what was sent.
func withoutImageHints(text string) string {
	before, hints, ok := cutLast(text, "\n\n")
	if !ok || before == "" {
		return text
	}
	for l := range strings.SplitSeq(hints, "\n") {
		if !imageHint.MatchString(l) {
			return text
		}
	}
	return before
}

func cutLast(s, sep string) (string, string, bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// MarshalJSON is the output without its images' data: the browser shows a
// tool's images from the file, not from the stream or the history.
func (o toolOutput) MarshalJSON() ([]byte, error) {
	var bs []json.RawMessage
	if json.Unmarshal(o.Content, &bs) != nil {
		return json.Marshal(struct {
			Content json.RawMessage `json:"content"`
		}{o.Content})
	}
	for i, raw := range bs {
		var b struct {
			Type     string `json:"type"`
			MimeType string `json:"mimeType"`
		}
		if json.Unmarshal(raw, &b) == nil && b.Type == "image" {
			bs[i], _ = json.Marshal(map[string]string{"type": "image", "mimeType": b.MimeType})
		}
	}
	return json.Marshal(struct {
		Content []json.RawMessage `json:"content"`
	}{bs})
}
