package skills

import (
	"io/fs"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/nebari-dev/javo/internal/files"
)

// crowded is a home whose folder dir has more entries than one listing
// gives.
type crowded struct {
	fstest.MapFS
	dir string
}

func (c crowded) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == c.dir {
		return nil, files.ErrFolderTooLarge
	}
	return c.MapFS.ReadDir(name)
}

// A folder too crowded to list is passed over: the skills elsewhere are
// still found.
func TestACrowdedFolderDoesNotHideTheOtherSkills(t *testing.T) {
	h := crowded{MapFS: fstest.MapFS{
		".pi/agent/skills/pdf/SKILL.md":    {Data: []byte("x")},
		".pi/agent/skills/many/a/SKILL.md": {Data: []byte("x")},
		".agents/skills/notes/SKILL.md":    {Data: []byte("x")},
	}, dir: ".pi/agent/skills/many"}
	got, err := find(h)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{".agents/skills/notes", ".pi/agent/skills/pdf"}; !slices.Equal(got, want) {
		t.Errorf("found %q, want %q", got, want)
	}
}
