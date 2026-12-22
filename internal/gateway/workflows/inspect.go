package workflows

import (
	"context"
	"io/fs"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/secrets"
	"github.com/nebari-dev/javo/internal/workflow"
)

// SecretFound is one of the publisher's own secret values in a file Tapas
// writes into the version: publishing is refused until it moves out.
type SecretFound struct {
	Path   string `json:"path" doc:"The file Tapas writes from the job that holds it"`
	Secret string `json:"secret" doc:"The name of your secret whose value it holds; the value is never shown"`
}

// CredentialWarning is a word of a file Tapas writes that looks like a
// credential: it does not stop the publish.
type CredentialWarning struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Kind string `json:"kind" doc:"What it looks like, such as password= or GitHub token (ghp_...); never the value"`
}

// credentialPatterns are words that are usually credentials. The first
// names its kind by the key it matched (password=, token=).
var credentialPatterns = []struct {
	kind string
	re   *regexp.Regexp
}{
	{"", regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9_])((?:api[_-]?|access[_-]?|secret[_-]?)?key|token|secret|password|passwd|pwd)\s*=\s*[^\s"'&]{4,}`)},
	{"AWS access key (AKIA...)", regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`)},
	{"API key (sk-...)", regexp.MustCompile(`\bsk-[A-Za-z0-9_-]{20,}`)},
	{"GitHub token (ghp_...)", regexp.MustCompile(`\bghp_[A-Za-z0-9]{36}\b`)},
}

// inspected is what inspect finds in the files Tapas writes.
type inspected struct {
	secrets   []SecretFound
	warnings  []CredentialWarning
	unchecked bool
}

// inspect looks through the files fsys adds to the folder (made; never
// pixi.lock, the environment's own) for the caller's secret values, by
// their fingerprints as the log redaction does (secrets.Lookout), and for
// words that look like credentials. unchecked says some secret values
// could not be looked for (no fingerprint yet, or no key).
func (a *API) inspect(ctx context.Context, fsys fs.FS, made map[string]bool) (inspected, error) {
	var out inspected
	paths := make([]string, 0, len(made))
	for p := range made {
		if p != workflow.PixiLock {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return out, nil
	}
	slices.Sort(paths)
	find, unchecked, err := secrets.Lookout(ctx, a.DB, a.Fingerprints, authn.User(ctx).ID)
	if err != nil {
		return out, problem.Internal("read secret fingerprints", err)
	}
	out.unchecked = unchecked
	for _, p := range paths {
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return out, folderError(err)
		}
		text := string(b)
		seen := map[string]bool{}
		for _, m := range find(text) {
			if !seen[m.Name] {
				seen[m.Name] = true
				out.secrets = append(out.secrets, SecretFound{Path: p, Secret: m.Name})
			}
		}
		for i, line := range strings.Split(text, "\n") {
			for _, c := range credentialPatterns {
				for _, m := range c.re.FindAllStringSubmatch(line, -1) {
					kind := c.kind
					if kind == "" {
						kind = strings.ToLower(m[1]) + "="
					}
					out.warnings = append(out.warnings, CredentialWarning{Path: p, Line: i + 1, Kind: kind})
				}
			}
		}
	}
	return out, nil
}

// refuseSecrets is the answer to a publish whose written files hold one
// of the publisher's secret values.
func refuseSecrets(found []SecretFound) error {
	if len(found) == 0 {
		return nil
	}
	return problem.New(http.StatusUnprocessableEntity, reasons.Msg(reasons.MsgWorkflowHoldsSecret, found[0].Path, found[0].Secret))
}
