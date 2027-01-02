package catalog_test

import (
	"regexp"
	"strings"
	"testing"

	"github.com/nebari-dev/javo/internal/connectors"
	"github.com/nebari-dev/javo/internal/connectors/catalog"
)

// Admins read the setup text in the web UI, which names the install by its
// own name (branding.name): the text never names the code base.
func TestSetupTextDoesNotNameTheCodeBase(t *testing.T) {
	word := regexp.MustCompile(`(?i)(?:^|[^\w/.$-])tapas(?:[^\w/.-]|\.(?:\W|$)|$)`)
	for _, e := range catalog.All() {
		for _, s := range []string{e.Name, e.Setup} {
			if m := word.FindString(s); m != "" {
				t.Errorf("%s names the code base (%q): %q", e.ID, m, s)
			}
		}
	}
}

// The shipped catalogue loads: every entry validates and ids and slugs are
// unique (Load refuses otherwise, as the cases below show).
func TestTheShippedCatalogueIsValid(t *testing.T) {
	entries, err := catalog.Load(catalog.Shipped)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"slack", "github", "notion", "hubspot", "google-gmail", "google-calendar", "google-drive", "greenhouse", "apollo"}
	for _, id := range want {
		e, ok := catalog.Get(id)
		if !ok {
			t.Errorf("no entry %s", id)
			continue
		}
		if e.Setup == "" || e.Docs == "" {
			t.Errorf("%s has no setup text or docs link", id)
		}
	}
	if len(entries) != len(catalog.All()) {
		t.Errorf("All has %d entries, Load %d", len(catalog.All()), len(entries))
	}
}

func TestAllReturnsACopy(t *testing.T) {
	all := catalog.All()
	all[0].Scopes = append(all[0].Scopes, "everything")
	all[0].Name = "changed"
	if e, _ := catalog.Get(all[0].ID); e.Name == "changed" || strings.Contains(strings.Join(e.Scopes, " "), "everything") {
		t.Fatalf("the catalogue changed through All: %+v", e)
	}
}

func TestLoadRefusesABadEntry(t *testing.T) {
	entry := func(fields string) string {
		base := map[string]string{
			"id": `"fake"`, "slug": `"fake"`, "name": `"Fake"`, "url": `"https://mcp.example.org/mcp"`,
			"oauthEndpoints": `"discovered"`, "setup": `"Paste a client."`, "docs": `"https://docs.example.org/mcp"`,
		}
		for _, kv := range strings.Split(fields, ";") {
			if k, v, ok := strings.Cut(kv, "="); ok {
				base[k] = v
			}
		}
		var parts []string
		for k, v := range base {
			if v != "-" {
				parts = append(parts, `"`+k+`":`+v)
			}
		}
		return "{" + strings.Join(parts, ",") + "}"
	}
	if _, err := catalog.Load([]byte(`{"entries":[` + entry("") + `]}`)); err != nil {
		t.Fatalf("the base entry is refused: %v", err)
	}
	for name, doc := range map[string]string{
		"duplicate id":          entry("") + "," + entry(`slug="other"`),
		"duplicate slug":        entry("") + "," + entry(`id="other"`),
		"bad id":                entry(`id="Fake_1"`),
		"bad slug":              entry(`slug="google-gmail"`),
		"http url":              entry(`url="http://mcp.example.org/mcp"`),
		"bad mode":              entry(`toolModes={"echo":"maybe"}`),
		"no setup":              entry(`setup=-`),
		"no docs":               entry(`docs=-`),
		"static without urls":   entry(`oauthEndpoints="static"`),
		"discovered with urls":  entry(`oauth={"authorizeUrl":"https://idp.example.org/a","tokenUrl":"https://idp.example.org/t"}`),
		"ends all, no page":     entry(`oauthEndpoints="static";oauth={"authorizeUrl":"https://idp.example.org/a","tokenUrl":"https://idp.example.org/t","revokeUrl":"https://idp.example.org/r","revokeEndsAccount":true}`),
		"ends all, no revoke":   entry(`oauthEndpoints="static";oauth={"authorizeUrl":"https://idp.example.org/a","tokenUrl":"https://idp.example.org/t","accessUrl":"https://idp.example.org/p","revokeEndsAccount":true}`),
		"http access page":      entry(`oauthEndpoints="static";oauth={"authorizeUrl":"https://idp.example.org/a","tokenUrl":"https://idp.example.org/t","accessUrl":"http://idp.example.org/p"}`),
		"unknown endpoint kind": entry(`oauthEndpoints="guessed"`),
		"unknown field":         entry(`colour="red"`),
		"reserved param":        entry(`authorizeParams={"redirect_uri":"https://evil.example.org/"}`),
		"reserved param case":   entry(`authorizeParams={"Client_ID":"x"}`),
		"empty param name":      entry(`authorizeParams={"":"x"}`),
		"long param value":      entry(`authorizeParams={"prompt":"` + strings.Repeat("x", 300) + `"}`),
		"destination no tools":  entry(`destinations=[{"tools":[],"arguments":{"to":"recipient"}}]`),
		"destination no args":   entry(`destinations=[{"tools":["send"],"arguments":{}}]`),
		"destination bad noun":  entry(`destinations=[{"tools":["send"],"arguments":{"to":"Recipient!"}}]`),
		"destination empty arg": entry(`destinations=[{"tools":["send"],"arguments":{"":"recipient"}}]`),
		"destination twice":     entry(`destinations=[{"tools":["send"],"arguments":{"to":"recipient"}},{"tools":["send"],"arguments":{"to":"address"}}]`),
		"destination field":     entry(`destinations=[{"tools":["send"],"arguments":{"to":"recipient"},"more":1}]`),
	} {
		if _, err := catalog.Load([]byte(`{"entries":[` + doc + `]}`)); err == nil {
			t.Errorf("%s: Load accepted it", name)
		}
	}
	// An empty address is allowed: the admin fills it in.
	if _, err := catalog.Load([]byte(`{"entries":[` + entry(`url=""`) + `]}`)); err != nil {
		t.Errorf("empty url: %v", err)
	}
}

// Google issues a refresh token only to a sign-in that asks for offline
// access, and on a later sign-in only with prompt=consent.
func TestGoogleEntriesAskForOfflineAccess(t *testing.T) {
	for _, id := range []string{"google-gmail", "google-calendar", "google-drive"} {
		e, ok := catalog.Get(id)
		if !ok {
			t.Fatalf("no entry %s", id)
		}
		if p := e.AuthorizeParams; p["access_type"] != "offline" || p["prompt"] != "consent" {
			t.Errorf("%s: authorize params %v", id, p)
		}
	}
}

// An entry copies into a connector that validates once it has an address.
func TestAnEntryBecomesAValidConnector(t *testing.T) {
	for _, e := range catalog.All() {
		c := e.Connector()
		if c.URL == "" {
			c.URL = "https://mcp.example.org/mcp"
		}
		if err := c.Validate(nil); err != nil {
			t.Errorf("%s: %v", e.ID, err)
		}
		if c.CatalogID != e.ID || c.Enabled {
			t.Errorf("%s: %+v", e.ID, c)
		}
	}
}

// GitHub's tools that only read run without an approval: an agent asks who
// it works for (get_me) before nearly anything else, and a tool with no
// mode is a write. Its tools that change something have no mode here.
func TestGitHubReadsNeedNoApproval(t *testing.T) {
	e, ok := catalog.Get("github")
	if !ok {
		t.Fatal("no github entry")
	}
	for _, tool := range []string{"get_me", "get_file_contents", "list_issues", "list_pull_requests", "search_repositories", "list_commits", "list_notifications", "get_discussion", "actions_list", "get_job_logs", "list_dependabot_alerts"} {
		if got := connectors.ModeOf(e.ToolModes, tool); got != connectors.ToolRead {
			t.Errorf("%s is %s, want read", tool, got)
		}
	}
	for _, tool := range []string{"create_issue", "merge_pull_request", "push_files", "delete_file", "actions_run_trigger"} {
		if got := connectors.ModeOf(e.ToolModes, tool); got != connectors.ToolWrite {
			t.Errorf("%s is %s, want write", tool, got)
		}
	}
}

// Apollo's tools that enrich, reveal or return contacts' emails and phone
// numbers, validate, search the paid company database, create contacts or
// touch sequences need an approval, and so does any tool the entry does
// not name (apollo_domain_purchase_create buys a domain).
func TestApolloSpendingAndChangesNeedApproval(t *testing.T) {
	e, ok := catalog.Get("apollo")
	if !ok {
		t.Fatal("no apollo entry")
	}
	for _, tool := range []string{
		"apollo_contacts_search", "apollo_contacts_activity_history", "apollo_mixed_companies_search", "apollo_people_match", "apollo_people_bulk_match", "apollo_organizations_enrich",
		"apollo_email_validation_validate", "apollo_webhook_result_show", "apollo_contacts_create",
		"apollo_emailer_campaigns_add_contact_ids", "apollo_emailer_campaigns_approve", "apollo_domain_purchase_create",
	} {
		if got := connectors.ModeOf(e.ToolModes, tool); got != connectors.ToolWrite {
			t.Errorf("%s is %s, want write", tool, got)
		}
	}
}

// Which argument of a tool says where the call acts is data beside the
// entry, so a limit on it reads as plain words; any other argument, tool
// or connector has none.
func TestDestinationsNameWhereACallActs(t *testing.T) {
	for _, tc := range []struct {
		catalog, tool, argument, noun string
	}{
		{"google-gmail", "send_message", "to", "recipient"},
		{"google-gmail", "reply", "bcc", "recipient"},
		{"github", "create_branch", "repo", "repository"},
		{"github", "create_branch", "owner", "account"},
		{"google-gmail", "send_message", "subject", ""},
		{"google-gmail", "search_threads", "to", ""},
		{"github", "search_code", "owner", ""},
		{"slack", "post", "channel", ""},
		{"no-such-entry", "send_message", "to", ""},
	} {
		noun, ok := catalog.ToolDestinations(tc.catalog, tc.tool)[tc.argument]
		if noun != tc.noun || ok != (tc.noun != "") {
			t.Errorf("%s %s %s: %q %v, want %q", tc.catalog, tc.tool, tc.argument, noun, ok, tc.noun)
		}
	}
	doc := `{"entries":[{"id":"fake","slug":"fake","name":"Fake","url":"https://mcp.example.org/mcp","oauthEndpoints":"discovered",` +
		`"setup":"Paste a client.","docs":"https://docs.example.org/mcp","destinations":[{"tools":["post"],"arguments":{"channel":"channel"}}]}]}`
	entries, err := catalog.Load([]byte(doc))
	if err != nil || len(entries[0].Destinations) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
}
