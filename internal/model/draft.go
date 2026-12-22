package model

import "strings"

// DraftRefPrefix is where drafts live in an app's repository: a draft is the
// branch drafts/<author>/<name>, its author an identity name.
const DraftRefPrefix = "refs/heads/drafts/"

// Draft is one draft of an app's code: its branch (Ref), who it is by and
// its name, the commit it is at, and its number, which its preview keeps.
type Draft struct {
	Ref    string
	Author string
	Name   string
	Head   string
	Number int32
}

// DraftRef is the branch of author's draft called name.
func DraftRef(author, name string) string { return DraftRefPrefix + author + "/" + name }

// ParseDraftRef is the author and name of a draft's branch; ok is false for
// any other ref.
func ParseDraftRef(ref string) (author, name string, ok bool) {
	rest, found := strings.CutPrefix(ref, DraftRefPrefix)
	if !found {
		return "", "", false
	}
	author, name, ok = strings.Cut(rest, "/")
	if !ok || author == "" || name == "" || strings.Contains(name, "/") {
		return "", "", false
	}
	return author, name, true
}
