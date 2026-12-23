package reasons

import (
	"regexp"
	"strings"
	"testing"
)

// The proxy's pages are read by anyone who opens an app: a heading of a few
// words, one or two plain sentences, the one thing to do, and no setting
// names, which mean nothing to someone who cannot change them.
func TestPagesArePlainAndShort(t *testing.T) {
	setting := regexp.MustCompile(`\b[a-z]+\.[a-z][A-Za-z]+\b|appsDomain|appsHost|urls\b|subdomain`)
	for code, p := range AllPages() {
		if p.Title == "" || p.What == "" || p.Todo == "" {
			t.Errorf("%s has empty copy: %+v", code, p)
		}
		if n := len(strings.Fields(p.Title)); n > 7 {
			t.Errorf("%s title has %d words: %q", code, n, p.Title)
		}
		if strings.HasSuffix(p.Title, ".") {
			t.Errorf("%s title is a sentence: %q", code, p.Title)
		}
		if n := strings.Count(p.What, ". ") + 1; n > 2 {
			t.Errorf("%s says what happened in %d sentences: %q", code, n, p.What)
		}
		for _, s := range []string{p.Title, p.What, p.Todo, p.Admin} {
			if m := setting.FindString(s); m != "" {
				t.Errorf("%s names the setting %q: %q", code, m, s)
			}
			if strings.ContainsAny(s, "—–") {
				t.Errorf("%s contains an em or en dash: %q", code, s)
			}
			if l := strings.ToLower(s); strings.Contains(l, "tapas") || strings.Contains(l, "javo") {
				t.Errorf("%s names the product: %q", code, s)
			}
		}
		if (p.Admin == "") != (p.AdminDoc == "") {
			t.Errorf("%s has an admin line without its guide page, or the other way round: %+v", code, p)
		}
	}
}

// A platform admin refused someone else's app is told what to do, and, on a
// line of its own, that the refusal goes away when apps get their own
// addresses, with the admin guide's page on them.
func TestAdminOpenPageAsksForTheOwner(t *testing.T) {
	p := PageFor(MsgAdminOpenNeedsAppsHost)
	if p.Title != "Ask the owner to share this app" {
		t.Errorf("Title = %q", p.Title)
	}
	if !strings.Contains(p.What, "act as you") {
		t.Errorf("What does not say the page could act as you: %q", p.What)
	}
	if !strings.HasSuffix(p.AdminDoc, "/admin/app-addresses/") || !strings.Contains(p.Admin, "own address") {
		t.Errorf("admin line %q, guide %q", p.Admin, p.AdminDoc)
	}
}

func TestPageForUnknownCodeIsTheServerError(t *testing.T) {
	if got := PageFor(MessageCode("Nope")); got != PageFor(MsgServerError) {
		t.Fatalf("got %+v", got)
	}
}
