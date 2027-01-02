package chatbridge

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Conversation is one saved conversation: a pi session in the bridge's
// session folder.
type Conversation struct {
	ID string `json:"id"`
	// Title is the session's name when pi has one, else the start of the
	// first message.
	Title     string    `json:"title"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// idPattern is a conversation id: a UUID in its canonical lower-case form.
var idPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether id can name a conversation.
func ValidID(id string) bool { return idPattern.MatchString(id) }

// sessionFile is the file pi saved the conversation id in, if any. Pi names
// it <timestamp>_<id>.jsonl.
func sessionFile(dir, id string) (string, bool) {
	if !ValidID(id) {
		return "", false
	}
	m, _ := filepath.Glob(filepath.Join(dir, "*_"+id+".jsonl"))
	if len(m) == 0 {
		return "", false
	}
	return m[0], true
}

// PublicSessions is the folder, in the folder dir of the bridge's
// conversations, of those whose answer others read (Command.Public): they hold
// others' words and are not the person's to list or go on with.
func PublicSessions(dir string) string { return filepath.Join(dir, "public") }

// PublicKept is how long after its last use a public conversation is deleted
// that the gateway did not delete, because the app was away then: longer than
// a gateway may still take up the message it answers.
const PublicKept = 48 * time.Hour

// sessionName is the name pi gives a conversation's file, with its id.
var sessionName = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}-[0-9]{2}-[0-9]{2}-[0-9]{3}Z_([0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12})\.jsonl$`)

// sweepPublic deletes the public conversations in dir last written before
// before, but for those held. The folder is in a person's home: a link in its
// place is refused, and any other file there left alone.
func sweepPublic(dir string, before time.Time, held func(id string) bool) error {
	is, err := os.Lstat(PublicSessions(dir))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(PublicSessions(dir))
	if err != nil {
		return err
	}
	defer root.Close()
	// What was opened is the folder itself, also when it was swapped just now.
	if at, err := root.Stat("."); err != nil || !os.SameFile(is, at) {
		return errors.Join(errors.New("the folder of public conversations is a link"), err)
	}
	entries, err := fs.ReadDir(root.FS(), ".")
	for _, e := range entries {
		id := sessionName.FindStringSubmatch(e.Name())
		info, ierr := e.Info()
		if id == nil || ierr != nil || !e.Type().IsRegular() || !info.ModTime().Before(before) || held(id[1]) {
			continue
		}
		err = errors.Join(err, root.Remove(e.Name()))
	}
	return err
}

// titleLen is the most runes of a first message a title keeps.
const titleLen = 80

// scanLimit is how much of a session file is read for its title.
const scanLimit = 4 << 20

// List returns the conversations saved in dir, the most recently changed
// first. Files that are not a conversation of the bridge are left out.
func List(dir string) ([]Conversation, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return []Conversation{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := []Conversation{}
	for _, e := range entries {
		name := e.Name()
		_, rest, ok := strings.Cut(name, "_")
		id := strings.TrimSuffix(rest, ".jsonl")
		if !ok || !e.Type().IsRegular() || !strings.HasSuffix(name, ".jsonl") || !ValidID(id) {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		c := Conversation{ID: id, UpdatedAt: info.ModTime().UTC()}
		c.CreatedAt, c.Title = readHeader(filepath.Join(dir, name))
		if c.CreatedAt.IsZero() {
			c.CreatedAt = c.UpdatedAt
		}
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b Conversation) int { return b.UpdatedAt.Compare(a.UpdatedAt) })
	return out, nil
}

// readHeader reads when a session started and its title.
func readHeader(path string) (time.Time, string) {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}, ""
	}
	defer f.Close()
	r := bufio.NewReaderSize(io.LimitReader(f, scanLimit), 64<<10)
	var created time.Time
	var name, first string
	for {
		line, err := readLine(r)
		if err != nil {
			break
		}
		var e struct {
			Type      string     `json:"type"`
			Timestamp string     `json:"timestamp"`
			Name      string     `json:"name"`
			Message   *piMessage `json:"message"`
		}
		if json.Unmarshal(line, &e) != nil {
			continue
		}
		switch {
		case e.Type == "session":
			created, _ = time.Parse(time.RFC3339Nano, e.Timestamp)
		case e.Type == "session_info":
			name = e.Name
		case e.Type == "message" && e.Message != nil && e.Message.Role == "user" && first == "":
			for _, b := range blocks(e.Message.Content) {
				if b.Type == "text" {
					first += b.Text
				}
			}
		}
	}
	title := name
	if title == "" {
		title = shorten(first)
	}
	return created.UTC(), title
}

// shorten is the first line of s, cut to titleLen runes.
func shorten(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	s = strings.TrimSpace(s)
	if utf8.RuneCountInString(s) <= titleLen {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:titleLen-1])) + "…"
}
