// Package catalog is the built-in catalogue of connectors: prefilled forms
// for well-known vendors' MCP servers. Enabling an entry copies it into a
// connector row; from then on only the row is read, so a later change here
// never changes a live connector.
//
// Each entry's address, endpoints, scopes and tool names were checked
// against the vendor's own documentation, linked in its docs field.
package catalog

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"sync"

	"github.com/nebari-dev/javo/internal/connectors"
)

// Shipped is the catalogue this build carries.
//
//go:embed catalog.json
var Shipped []byte

// How an entry's OAuth endpoints are found (Entry.OAuthEndpoints).
const (
	// EndpointsDiscovered: from the MCP server's metadata (RFC 9728, RFC 8414).
	EndpointsDiscovered = "discovered"
	// EndpointsStatic: the entry's OAuth addresses.
	EndpointsStatic = "static"
)

// Entry is one catalogue entry.
type Entry struct {
	ID   string `json:"id"`
	Slug string `json:"slug"`
	Name string `json:"name"`
	// URL is the vendor's hosted MCP server; empty when there is none to
	// name and the admin fills it in.
	URL            string                         `json:"url"`
	Scopes         []string                       `json:"scopes"`
	ToolModes      map[string]connectors.ToolMode `json:"toolModes"`
	OAuthEndpoints string                         `json:"oauthEndpoints"`
	OAuth          Endpoints                      `json:"oauth"`
	// AuthorizeParams are extra parameters each sign-in sends to the
	// authorize endpoint, for a vendor that needs them (Google issues a
	// refresh token only with access_type=offline).
	AuthorizeParams map[string]string `json:"authorizeParams,omitempty"`
	// IdentityScopes are asked for beside Scopes when an admin signs in to a
	// shared account, for a service that names the account only then. They
	// give no access to what the account holds.
	// A person's own sign-in asks for openid alone of them, which gives the
	// account's id and no name.
	IdentityScopes []string `json:"identityScopes,omitempty"`
	// Setup tells the admin what to do at the vendor; Docs links the
	// vendor's page for its MCP server.
	Setup string `json:"setup"`
	Docs  string `json:"docs"`
	// Destinations say which arguments of which tools name where a call
	// acts, so a limit on one reads as plain words ("only to channel C1").
	// They change no decision and are not copied into a connector.
	Destinations []Destinations `json:"destinations,omitempty"`
}

// Destinations is, for each of Tools, the arguments that name where a call
// acts, each with a noun for it ("recipient", "repository").
type Destinations struct {
	Tools     []string          `json:"tools"`
	Arguments map[string]string `json:"arguments"`
}

// Endpoints are an entry's static OAuth addresses.
type Endpoints struct {
	AuthorizeURL string `json:"authorizeUrl,omitempty"`
	TokenURL     string `json:"tokenUrl,omitempty"`
	RevokeURL    string `json:"revokeUrl,omitempty"`
	// RevokeEndsAccount: revoking one token at RevokeURL ends every token
	// the service gave for the same account, whichever client or connector
	// it was for, not that token alone.
	RevokeEndsAccount bool `json:"revokeEndsAccount,omitempty"`
	// AccessURL is the service's page where a person ends the access
	// themselves; needed with RevokeEndsAccount.
	AccessURL string `json:"accessUrl,omitempty"`
}

// Connector is the connector enabling e makes, still turned off and with
// no OAuth client, which the admin adds.
func (e Entry) Connector() connectors.Connector {
	return connectors.Connector{
		Slug: e.Slug, Name: e.Name, CatalogID: e.ID, URL: e.URL,
		OAuth: connectors.OAuth{
			AuthorizeURL: e.OAuth.AuthorizeURL, TokenURL: e.OAuth.TokenURL, RevokeURL: e.OAuth.RevokeURL,
			AuthorizeParams: maps.Clone(e.AuthorizeParams),
		},
		Scopes: slices.Clone(e.Scopes), AllowedGroups: []string{}, ToolModes: maps.Clone(e.ToolModes),
	}
}

func (e Entry) clone() Entry {
	e.Scopes, e.ToolModes, e.AuthorizeParams = slices.Clone(e.Scopes), maps.Clone(e.ToolModes), maps.Clone(e.AuthorizeParams)
	e.IdentityScopes = slices.Clone(e.IdentityScopes)
	e.Destinations = slices.Clone(e.Destinations)
	for i, d := range e.Destinations {
		e.Destinations[i] = Destinations{Tools: slices.Clone(d.Tools), Arguments: maps.Clone(d.Arguments)}
	}
	return e
}

// nounPattern is a destination's noun: lowercase words.
var nounPattern = regexp.MustCompile(`^[a-z]+( [a-z]+){0,3}$`)

// checkDestinations refuses a group with no tools or no arguments, an
// empty tool or argument name, a noun that is not one to four lowercase
// words, and a tool's argument named twice.
func checkDestinations(ds []Destinations) error {
	seen := map[[2]string]bool{}
	for i, d := range ds {
		if len(d.Tools) == 0 || len(d.Arguments) == 0 {
			return fmt.Errorf("destinations %d needs tools and arguments", i)
		}
		for arg, noun := range d.Arguments {
			if arg == "" || !nounPattern.MatchString(noun) {
				return fmt.Errorf("destinations %d: argument %q needs a name and a noun of lowercase words", i, arg)
			}
		}
		for _, tool := range d.Tools {
			if tool == "" {
				return fmt.Errorf("destinations %d: a tool has no name", i)
			}
			for arg := range d.Arguments {
				if seen[[2]string{tool, arg}] {
					return fmt.Errorf("destinations: %s %s is named twice", tool, arg)
				}
				seen[[2]string{tool, arg}] = true
			}
		}
	}
	return nil
}

var idPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{1,40}$`)

// paramName is an extra authorize parameter's name.
var paramName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// Bounds of an entry's extra authorize parameters.
const (
	maxParams     = 8
	maxParamValue = 256
)

// reservedParams are the authorize parameters Tapas sets itself, or that
// would change what the sign-in is; an entry may not set them.
var reservedParams = []string{
	"response_type", "client_id", "redirect_uri", "scope", "state", "code_challenge", "code_challenge_method",
	"resource", "request", "request_uri", "response_mode", "nonce",
}

// checkParams refuses extra authorize parameters that are too many, too
// long, oddly named, or ones Tapas sets itself.
func checkParams(p map[string]string) error {
	if len(p) > maxParams {
		return fmt.Errorf("at most %d authorizeParams", maxParams)
	}
	for k, v := range p {
		if !paramName.MatchString(k) || slices.Contains(reservedParams, k) {
			return fmt.Errorf("authorizeParams name %q is not lowercase letters, digits and underscores, or is one Tapas sets", k)
		}
		if v == "" || len(v) > maxParamValue {
			return fmt.Errorf("authorizeParams %s needs a value of 1 to %d bytes", k, maxParamValue)
		}
	}
	return nil
}

// Load reads a catalogue and refuses it when an entry does not validate or
// an id or slug repeats.
func Load(b []byte) ([]Entry, error) {
	var doc struct {
		Entries []Entry `json:"entries"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("catalog: %w", err)
	}
	ids, slugs := map[string]bool{}, map[string]bool{}
	var errs []error
	for i, e := range doc.Entries {
		if err := check(e); err != nil {
			errs = append(errs, fmt.Errorf("catalog entry %d (%s): %w", i, e.ID, err))
		}
		if ids[e.ID] || slugs[e.Slug] {
			errs = append(errs, fmt.Errorf("catalog entry %d (%s): id or slug repeats", i, e.ID))
		}
		ids[e.ID], slugs[e.Slug] = true, true
	}
	if len(doc.Entries) == 0 {
		errs = append(errs, errors.New("catalog: no entries"))
	}
	return doc.Entries, errors.Join(errs...)
}

func check(e Entry) error {
	if !idPattern.MatchString(e.ID) {
		return errors.New("id is not lowercase letters, digits and dashes")
	}
	if e.Setup == "" || connectors.CheckURL(e.Docs, nil) != nil {
		return errors.New("setup text and an https docs link are required")
	}
	if err := checkParams(e.AuthorizeParams); err != nil {
		return err
	}
	if err := checkDestinations(e.Destinations); err != nil {
		return err
	}
	static := e.OAuth != Endpoints{}
	switch e.OAuthEndpoints {
	case EndpointsDiscovered:
		if static {
			return errors.New("discovered endpoints with static OAuth addresses")
		}
	case EndpointsStatic:
		if e.OAuth.AuthorizeURL == "" || e.OAuth.TokenURL == "" {
			return errors.New("static endpoints need authorizeUrl and tokenUrl")
		}
	default:
		return fmt.Errorf("oauthEndpoints %q is not discovered or static", e.OAuthEndpoints)
	}
	if e.OAuth.RevokeEndsAccount && (e.OAuth.RevokeURL == "" || e.OAuth.AccessURL == "") {
		return errors.New("revokeEndsAccount needs revokeUrl and accessUrl")
	}
	if e.OAuth.AccessURL != "" && connectors.CheckURL(e.OAuth.AccessURL, nil) != nil {
		return errors.New("accessUrl is not an https address")
	}
	c := e.Connector()
	if c.URL == "" {
		// The admin fills the address in; everything else is checked as it
		// will be saved.
		c.URL = "https://mcp.example.org/mcp"
	}
	return c.Validate(nil)
}

var shipped = sync.OnceValue(func() []Entry {
	entries, err := Load(Shipped)
	if err != nil {
		// The catalogue is part of the build and its test loads it.
		panic(err)
	}
	return entries
})

// All returns a copy of the shipped catalogue's entries, in its order.
func All() []Entry {
	out := make([]Entry, 0, len(shipped()))
	for _, e := range shipped() {
		out = append(out, e.clone())
	}
	return out
}

// IdentityScopes are the IdentityScopes of c's entry while c still signs in
// where the entry says; none for any other connector, whose server may
// refuse them.
func IdentityScopes(c connectors.Connector) []string {
	e, ok := Get(c.CatalogID)
	if !ok || e.OAuth.AuthorizeURL == "" || e.OAuth.AuthorizeURL != c.OAuth.AuthorizeURL {
		return nil
	}
	return e.IdentityScopes
}

// RevokeEndsAccount reports whether revoking a token at revokeURL ends every
// token the service gave for the same account, and the service's page where a
// person ends the access themselves. It goes by the address, so it holds for
// any connector that revokes there, made from an entry or not.
func RevokeEndsAccount(revokeURL string) (accessURL string, ends bool) {
	for _, e := range shipped() {
		if e.OAuth.RevokeEndsAccount && e.OAuth.RevokeURL == revokeURL {
			return e.OAuth.AccessURL, true
		}
	}
	return "", false
}

// Get returns a copy of the shipped entry with id.
func Get(id string) (Entry, bool) {
	for _, e := range shipped() {
		if e.ID == id {
			return e.clone(), true
		}
	}
	return Entry{}, false
}

// ToolDestinations is the noun for each argument of tool, by the tool's own
// name, that names where a call of it acts, as the shipped entry id says;
// nil when it says none.
func ToolDestinations(id, tool string) map[string]string {
	var out map[string]string
	for _, e := range shipped() {
		if e.ID != id {
			continue
		}
		for _, d := range e.Destinations {
			if !slices.Contains(d.Tools, tool) {
				continue
			}
			if out == nil {
				out = map[string]string{}
			}
			maps.Copy(out, d.Arguments)
		}
	}
	return out
}
