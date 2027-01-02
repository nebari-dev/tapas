package chat

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"

	"github.com/nebari-dev/javo/internal/chatbridge"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/reasons"
)

// channelKey is the context key of the channel (inChannel) whose app is
// asked in place of the caller's chat app (Channel).
type channelKey struct{}

// inChannel is the model.Channel id, and left how many more bytes its pod may
// send for this question, over every call: what answers there may be a
// program the channel's agent wrote.
type inChannel struct {
	id   string
	left *atomic.Int64
}

// channelMost is inChannel.left at first: more than a long reply, read again
// a few times, takes. Files the pod gives are bounded by their own size.
const channelMost = 64 << 20

// lookWait bounds one look at who a channel's pod is (worksFor).
const lookWait = 5 * time.Second

// errChannelMost ends what a channel's pod sends past channelMost.
var errChannelMost = errors.New("chat: the channel's app sent too much")

// bounded is body, counted against c.left.
type bounded struct {
	io.ReadCloser
	c inChannel
}

func (b bounded) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if b.c.left.Add(-int64(n)) < 0 {
		return 0, errChannelMost
	}
	return n, err
}

// channelWait is how long Channel waits for the app to start: the first
// time its volume is made and its environment installed.
const channelWait = 5 * time.Minute

// Channel is ctx for asking the caller's app that works for the Slack
// channel place, which it makes or starts and waits for; starting is called
// once when it has to wait. Ask, Rejoin, Stop and OpenFile with it reach
// that app and no other, and nothing in the caller's home.
func (a *API) Channel(ctx context.Context, place string, starting func()) (context.Context, error) {
	if err := a.refuse(ctx); err != nil {
		return nil, err
	}
	if a.StartChannel == nil {
		return nil, chatProblem(http.StatusConflict, reasons.MsgChannelUnavailable)
	}
	wait, cancel := context.WithTimeout(ctx, channelWait)
	defer cancel()
	for waited := false; ; waited = true {
		ch, app, err := a.StartChannel(wait, place)
		if err == nil && app != nil {
			in := context.WithValue(ctx, channelKey{}, newInChannel(ch.ID))
			if _, err = a.chatApp(in); err == nil {
				return in, a.DB.Channels().Use(ctx, ch.ID, time.Now())
			}
		}
		switch {
		case wait.Err() != nil && ctx.Err() == nil:
			return nil, chatProblem(http.StatusGatewayTimeout, reasons.MsgChannelSlow)
		case err != nil && !errors.Is(err, ErrAway):
			return nil, err
		case !waited:
			starting()
		}
		select {
		case <-wait.Done():
		case <-time.After(rejoinEvery):
		}
	}
}

func newInChannel(id string) inChannel {
	c := inChannel{id: id, left: new(atomic.Int64)}
	c.left.Store(channelMost)
	return c
}

// channelApp is findApp for the channel in ctx: the caller's app that
// answers there, and none once the channel is closed.
func (a *API) channelApp(ctx context.Context) (*model.App, *model.Template, error) {
	owner := authn.User(ctx).ID
	ch, err := a.openChannel(ctx)
	if err != nil {
		return nil, nil, err
	}
	apps, err := a.DB.Apps().List(ctx, owner, false)
	if err != nil {
		return nil, nil, problem.Internal("listing apps", err)
	}
	for i := range apps {
		if apps[i].Owner != owner || apps[i].Channel != ch.ID {
			continue
		}
		t, err := a.DB.Templates().Get(ctx, apps[i].Template)
		if err == nil && t.Spec.Kind == model.KindChannel {
			return &apps[i], &t, nil
		}
	}
	return nil, nil, nil
}

// openChannel is the channel in ctx, the caller's; an error once it is
// closed.
func (a *API) openChannel(ctx context.Context) (model.Channel, error) {
	in, _ := ctx.Value(channelKey{}).(inChannel)
	ch, err := a.DB.Channels().Get(ctx, in.id)
	if err != nil {
		return ch, problem.Internal("reading a channel", err)
	}
	if ch.Closed() || ch.Owner != authn.User(ctx).ID {
		return ch, chatProblem(http.StatusConflict, reasons.MsgChannelClosed)
	}
	return ch, nil
}

// stillOpen is answer and err, but for the answer of a channel's app whose
// channel was closed while it was written: that one is nobody's.
func (a *API) stillOpen(ctx context.Context, answer Answer, err error) (Answer, error) {
	if ctx.Value(channelKey{}) == nil {
		return answer, err
	}
	if _, closed := a.openChannel(context.WithoutCancel(ctx)); closed != nil {
		return Answer{}, closed
	}
	return answer, err
}

// worksFor reports whether the pod at base says it was built for the
// channel id: one that does not may have the person's home. Only its own
// whole answer counts, not where it sends the gateway.
func (a *API) worksFor(ctx context.Context, base, id string) bool {
	ctx, cancel := context.WithTimeout(ctx, lookWait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/healthz", nil)
	if err != nil {
		return false
	}
	resp, err := a.do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK && resp.Header.Get(chatbridge.ChannelHeader) == id
}

// openChannelFile is OpenFile from the volume of the channel in ctx. A file
// whose size the pod does not say is refused: it could go on without an end.
func (a *API) openChannelFile(ctx context.Context, rel string) (io.ReadCloser, int64, error) {
	t, err := a.chatApp(ctx)
	if err != nil {
		return nil, 0, err
	}
	resp, err := a.request(ctx, t, http.MethodGet, (&url.URL{Path: "/v1/files/" + rel}).EscapedPath(), nil)
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength < 0 {
		resp.Body.Close()
		return nil, 0, chatProblem(http.StatusBadGateway, reasons.MsgChatUnavailable)
	}
	return resp.Body, resp.ContentLength, nil
}
