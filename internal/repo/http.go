package repo

import (
	"errors"
	"net/http"
	"strings"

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
func UploadOnly(open Opener) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch service(r) {
		case uploadPack:
		case receivePack:
			http.Error(w, "this address only reads", http.StatusForbidden)
			return
		default:
			http.NotFound(w, r)
			return
		}
		repo, err := open(r)
		if err != nil {
			fail(w, err)
			return
		}
		if r.Method == http.MethodGet {
			repo.advertise(w, r, uploadPack)
			return
		}
		repo.uploadPack(w, r)
	})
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
