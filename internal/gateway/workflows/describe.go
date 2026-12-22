package workflows

import (
	"io/fs"
	"path"
	"strings"

	"github.com/nebari-dev/javo/internal/model"
)

// describe is what a job's generated SKILL.md says it does: the first
// sentence of the folder's README, else of the docstring or opening
// comment of the script its command runs, else what it runs. Never the
// job's name, which says nothing a colleague does not already read.
func describe(src jobSource, base fs.FS) string {
	var tries []func() string
	for _, name := range []string{"README.md", "README", "README.txt"} {
		tries = append(tries, func() string { return firstSentence(readmeProse(readSmall(base, name))) })
	}
	if src.script != "" && path.Dir(src.script) == src.folder {
		tries = append(tries, func() string { return firstSentence(leadingComment(readSmall(base, path.Base(src.script)))) })
	}
	for _, try := range tries {
		if s := try(); s != "" && model.VisibleText(s) {
			return s
		}
	}
	runs := path.Base(src.job.Spec.Source.Path)
	if src.script != "" {
		runs = path.Base(src.script)
	}
	if runs == "" || runs == "." {
		return "Runs " + strings.Join(src.job.Spec.Command, " ") + "."
	}
	return "Runs " + runs + "."
}

// readSmall is the start of a file of fsys, "" when there is none: only
// its first sentence is wanted.
func readSmall(fsys fs.FS, name string) string {
	f, err := fsys.Open(name)
	if err != nil {
		return ""
	}
	defer f.Close()
	b := make([]byte, 8<<10)
	n, _ := f.Read(b)
	return strings.ReplaceAll(string(b[:n]), "\r\n", "\n")
}

// readmeProse is the first paragraph of a README that is prose: not a
// heading, front matter, an image or badge, HTML or a code block.
func readmeProse(s string) string {
	if rest, ok := strings.CutPrefix(s, "---\n"); ok {
		if _, after, ok := strings.Cut(rest, "\n---\n"); ok {
			s = after
		}
	}
	for para := range strings.SplitSeq(s, "\n\n") {
		p := strings.TrimSpace(para)
		if p == "" || strings.HasPrefix(p, "#") || strings.HasPrefix(p, "```") || strings.HasPrefix(p, "<") ||
			strings.HasPrefix(p, "![") || strings.HasPrefix(p, "[![") || strings.HasPrefix(p, "=") || strings.HasPrefix(p, "-") {
			continue
		}
		return p
	}
	return ""
}

// leadingComment is a script's opening docstring, in triple quotes of either kind,
// or its first run of # comment lines, past a #! line and an encoding line.
func leadingComment(s string) string {
	lines := strings.Split(s, "\n")
	i := 0
	for i < len(lines) && (strings.HasPrefix(lines[i], "#!") || strings.Contains(lines[i], "coding") && strings.HasPrefix(lines[i], "#") || strings.TrimSpace(lines[i]) == "") {
		i++
	}
	rest := strings.TrimSpace(strings.Join(lines[i:], "\n"))
	for _, q := range []string{`"""`, `'''`} {
		if body, ok := strings.CutPrefix(rest, q); ok {
			doc, _, _ := strings.Cut(body, q)
			para, _, _ := strings.Cut(strings.TrimSpace(doc), "\n\n")
			return para
		}
	}
	var comment []string
	for ; i < len(lines) && strings.HasPrefix(lines[i], "#"); i++ {
		comment = append(comment, strings.TrimSpace(strings.TrimLeft(lines[i], "#")))
	}
	return strings.Join(comment, "\n")
}

// firstSentence is text's first sentence on one line, ended with a full
// stop, at most 300 characters.
func firstSentence(text string) string {
	s := strings.Join(strings.Fields(text), " ")
	for i, r := range s {
		if (r == '.' || r == '!' || r == '?') && (i+1 == len(s) || s[i+1] == ' ') {
			s = s[:i+1]
			break
		}
	}
	if s == "" {
		return ""
	}
	if r := []rune(s); len(r) > 300 {
		cut := string(r[:300])
		if sp := strings.LastIndex(cut, " "); sp > 0 {
			cut = cut[:sp]
		}
		return cut + "..."
	}
	if !strings.ContainsAny(s[len(s)-1:], ".!?") {
		s += "."
	}
	return s
}
