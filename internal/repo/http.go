package repo

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/format/pktline"
	"github.com/go-git/go-git/v5/plumbing/protocol/packp"
	"github.com/go-git/go-git/v5/plumbing/transport"
	"github.com/go-git/go-git/v5/plumbing/transport/server"
)

// Git's smart HTTP services.
const (
	uploadPack  = "git-upload-pack"
	receivePack = "git-receive-pack"
)

// maxRequestBytes bounds what one Git request may send: a fetch's wants and
// haves, or (with pushes) a pack.
const maxRequestBytes = MaxTotalBytes + 1<<20

// Opener finds the repository a request is for, once the request is
// allowed; an error ends the request (an *HTTPError says how).
type Opener func(*http.Request) (*Repo, error)

// HTTPError is a refusal with its status and plain words.
type HTTPError struct {
	Status int
	Text   string
}

func (e *HTTPError) Error() string { return e.Text }

// UploadOnly serves Git's smart HTTP for fetching and cloning only, at
// "/info/refs?service=git-upload-pack" and "/git-upload-pack" below where it
// is mounted. A push is refused.
func UploadOnly(open Opener) http.Handler { return Serve(Service{Open: open}) }

// Service is what Serve needs: Open finds the repository a request is
// for, once allowed. Push decides whether a push may make the branch
// updates it asks for (an *HTTPError's text reaches the person; nil Push
// refuses every push); Save keeps the repository once a push is applied.
// A push applies only when each branch is where the pusher saw it.
type Service struct {
	Open Opener
	Push func(*http.Request, []RefUpdate) error
	Save func(*http.Request, *Repo) error
}

// slots bounds the Git requests one process serves at once: each holds a
// repository (up to its limit) in memory.
var slots = make(chan struct{}, 8)

// Serve serves Git's smart HTTP below where it is mounted: fetching and
// cloning, and pushing when s.Push is set.
func Serve(s Service) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-r.Context().Done():
			return
		}
		svc := service(r)
		switch {
		case svc == uploadPack:
		case svc == receivePack && s.Push != nil:
		case svc == receivePack:
			http.Error(w, "this address only reads", http.StatusForbidden)
			return
		default:
			http.NotFound(w, r)
			return
		}
		repo, err := s.Open(r)
		if err != nil {
			fail(w, err)
			return
		}
		switch {
		case r.Method == http.MethodGet:
			repo.advertise(w, r, svc)
		case svc == uploadPack:
			repo.uploadPack(w, r)
		default:
			repo.receivePack(w, r, s)
		}
	})
}

// receivePack applies a push s.Push allows and s.Save keeps; any refusal
// answers every branch with its reason, which git shows the person.
func (r *Repo) receivePack(w http.ResponseWriter, req *http.Request, s Service) {
	ask := packp.NewReferenceUpdateRequest()
	if err := ask.Decode(http.MaxBytesReader(w, req.Body, maxRequestBytes)); err != nil {
		http.Error(w, "the push could not be read", http.StatusBadRequest)
		return
	}
	if ask.Packfile != nil {
		pack, err := io.ReadAll(ask.Packfile)
		_ = ask.Packfile.Close()
		if err != nil {
			http.Error(w, "the push could not be read", http.StatusBadRequest)
			return
		}
		// A push that only removes branches sends no pack.
		ask.Packfile = nil
		if len(pack) > 0 {
			if err := checkPack(pack); err != nil {
				refuseAll(w, ask, err.Error())
				return
			}
			ask.Packfile = io.NopCloser(bytes.NewReader(pack))
		}
	}
	updates := make([]RefUpdate, len(ask.Commands))
	for i, c := range ask.Commands {
		updates[i] = RefUpdate{Name: c.Name.String(), Old: hashText(c.Old), New: hashText(c.New)}
	}
	refuse := func(why string) { refuseAll(w, ask, why) }
	for _, u := range updates {
		have, _ := r.st.Reference(plumbing.ReferenceName(u.Name))
		if (have == nil && u.Old != "") || (have != nil && have.Hash().String() != u.Old) {
			refuse("it changed since you fetched it: fetch, then push again")
			return
		}
	}
	if err := s.Push(req, updates); err != nil {
		refuse(err.Error())
		return
	}
	sess, err := r.server().NewReceivePackSession(endpoint, nil)
	if err != nil {
		fail(w, err)
		return
	}
	rs, err := sess.ReceivePack(req.Context(), ask)
	if err != nil {
		if rs == nil {
			refuse("the push could not be applied")
			return
		}
		reportStatus(w, rs)
		return
	}
	for _, u := range updates {
		if u.New == "" {
			continue
		}
		if err := r.checkReachable(plumbing.NewHash(u.New)); err != nil {
			// Put every branch back where it was: nothing of the push stays.
			for _, b := range updates {
				name := plumbing.ReferenceName(b.Name)
				if b.Old == "" {
					_ = r.st.RemoveReference(name)
				} else {
					_ = r.st.SetReference(plumbing.NewHashReference(name, plumbing.NewHash(b.Old)))
				}
			}
			refuse(err.Error())
			return
		}
	}
	if s.Save != nil {
		if err := s.Save(req, r); err != nil {
			refuse(err.Error())
			return
		}
	}
	reportStatus(w, rs)
}

// refuseAll answers every branch of a push with why, which git shows.
func refuseAll(w http.ResponseWriter, ask *packp.ReferenceUpdateRequest, why string) {
	rs := packp.NewReportStatus()
	rs.UnpackStatus = "ok"
	for _, c := range ask.Commands {
		rs.CommandStatuses = append(rs.CommandStatuses, &packp.CommandStatus{ReferenceName: c.Name, Status: why})
	}
	reportStatus(w, rs)
}

func reportStatus(w http.ResponseWriter, rs *packp.ReportStatus) {
	w.Header().Set("Content-Type", "application/x-"+receivePack+"-result")
	w.Header().Set("Cache-Control", "no-cache")
	if rs != nil {
		_ = rs.Encode(w)
	}
}

func hashText(h plumbing.Hash) string {
	if h.IsZero() {
		return ""
	}
	return h.String()
}

// service is the Git service a request asks for: from the advertisement's
// query on GET .../info/refs, or the POST's path. Empty for anything else.
func service(r *http.Request) string {
	switch {
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/info/refs"):
		return r.URL.Query().Get("service")
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+uploadPack):
		return uploadPack
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/"+receivePack):
		return receivePack
	}
	return ""
}

func fail(w http.ResponseWriter, err error) {
	var he *HTTPError
	if errors.As(err, &he) {
		if he.Status == http.StatusUnauthorized {
			// Git sends credentials only when asked for them.
			w.Header().Set("WWW-Authenticate", `Basic realm="Tapas"`)
		}
		http.Error(w, he.Text, he.Status)
		return
	}
	http.Error(w, "the repository could not be read", http.StatusInternalServerError)
}

// endpoint is the one endpoint the in-memory server knows.
var endpoint = func() *transport.Endpoint {
	ep, err := transport.NewEndpoint("/repo")
	if err != nil {
		panic(err)
	}
	return ep
}()

func (r *Repo) server() transport.Transport {
	return server.NewServer(server.MapLoader{endpoint.String(): r.st})
}

func (r *Repo) advertise(w http.ResponseWriter, req *http.Request, svc string) {
	var refs *packp.AdvRefs
	var err error
	if svc == uploadPack {
		var s transport.UploadPackSession
		if s, err = r.server().NewUploadPackSession(endpoint, nil); err == nil {
			refs, err = s.AdvertisedReferencesContext(req.Context())
		}
	} else {
		var s transport.ReceivePackSession
		if s, err = r.server().NewReceivePackSession(endpoint, nil); err == nil {
			refs, err = s.AdvertisedReferencesContext(req.Context())
		}
	}
	if err != nil {
		fail(w, err)
		return
	}
	refs.Prefix = [][]byte{[]byte("# service=" + svc), pktline.Flush}
	w.Header().Set("Content-Type", "application/x-"+svc+"-advertisement")
	w.Header().Set("Cache-Control", "no-cache")
	_ = refs.Encode(w)
}

func (r *Repo) uploadPack(w http.ResponseWriter, req *http.Request) {
	ask := packp.NewUploadPackRequest()
	if err := ask.Decode(http.MaxBytesReader(w, req.Body, maxRequestBytes)); err != nil {
		http.Error(w, "the request could not be read", http.StatusBadRequest)
		return
	}
	s, err := r.server().NewUploadPackSession(endpoint, nil)
	if err != nil {
		fail(w, err)
		return
	}
	resp, err := s.UploadPack(req.Context(), ask)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/x-"+uploadPack+"-result")
	w.Header().Set("Cache-Control", "no-cache")
	_ = resp.Encode(w)
}
