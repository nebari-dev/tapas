package approvals

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"github.com/nebari-dev/javo/internal/gateway/proxy"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/store"
)

// CallbackTimeout bounds one callback to an app.
const CallbackTimeout = 5 * time.Second

// AppPoster sends an approval callback to the app that asked, and to no
// other address: the app's own backend as the app proxy reaches it (Resolve),
// at the app's path prefix plus the request's callback path. It carries no
// credential and follows no redirect.
type AppPoster struct {
	DB      *store.Store
	Resolve func(ctx context.Context, app *model.App, tpl *model.Template) (proxy.Backend, error)
	// Client defaults to one with CallbackTimeout that follows no redirect.
	Client *http.Client
}

// errAppGone is an app that was deleted or moved since it asked.
var errAppGone = errors.New("the app that asked is gone")

// Send posts body to r's app; any answer but 2xx is an error.
func (p *AppPoster) Send(ctx context.Context, r store.ApprovalRequest, body []byte) error {
	app, err := p.DB.Apps().GetByObjectName(ctx, r.AppName)
	if errors.Is(err, store.ErrNotFound) || err == nil && (app.Namespace != r.AppNamespace || app.Owner != r.AppOwner) {
		return errAppGone
	}
	if err != nil {
		return err
	}
	var tpl *model.Template
	if t, err := p.DB.Templates().Get(ctx, app.Template); err == nil {
		tpl = &t
	}
	be, err := p.Resolve(ctx, &app, tpl)
	if err != nil {
		return err
	}
	u := *be.URL
	u.Path = be.Prefix + r.CallbackPath
	if be.StripPrefix {
		u.Path = r.CallbackPath
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return err
	}
	for k, v := range be.Headers {
		req.Header[k] = v
	}
	if be.StripPrefix && be.Prefix != "" {
		req.Header.Set("X-Forwarded-Prefix", be.Prefix)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.client().Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the app answered %d", resp.StatusCode)
	}
	return nil
}

func (p *AppPoster) client() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return callbackClient
}

// callbackClient reaches apps directly, as the app proxy does, never
// through an outbound proxy from the environment, and follows no redirect.
var callbackClient = func() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DialContext = (&net.Dialer{Timeout: 2 * time.Second}).DialContext
	return &http.Client{
		Transport:     tr,
		Timeout:       CallbackTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}()
