package apps

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/nebari-dev/javo/internal/authz"
	"github.com/nebari-dev/javo/internal/controller/workspace"
	"github.com/nebari-dev/javo/internal/gateway/authn"
	"github.com/nebari-dev/javo/internal/gateway/problem"
	"github.com/nebari-dev/javo/internal/model"
	"github.com/nebari-dev/javo/internal/netprobe"
	"github.com/nebari-dev/javo/internal/reasons"
	"github.com/nebari-dev/javo/internal/store"
)

// channelAppProblem refuses app, made from t in a Slack channel, where it
// could not run from its own files alone.
func (s *Workspaces) channelAppProblem(ctx context.Context, app *model.App, t *model.Template) error {
	c, err := s.db.Channels().Get(ctx, app.Channel)
	if err != nil {
		return problem.Internal("read channel", err)
	}
	if err := workspace.ChannelAppProblem(app, t, c.Folders()); err != nil {
		return problem.FieldError("file", reasons.MsgChannelAppRefused, err)
	}
	return nil
}

// StartChannel makes, or starts again, the caller's app that works for the
// Slack channel place ("<workspace>/<channel>"), within what they may run,
// and returns it with its channel. The app is nil while the channel's volume
// is being made. A failed start is an error in the catalog's words.
func (s *Workspaces) StartChannel(ctx context.Context, place string) (model.Channel, *model.App, error) {
	u := authn.User(ctx)
	tpls, err := s.db.Templates().List(ctx)
	if err != nil {
		return model.Channel{}, nil, problem.Internal("list templates", err)
	}
	kinds := map[string]string{}
	req := appRequest{answersChannel: true}
	for i := range tpls {
		t := &tpls[i]
		kinds[t.Name] = t.Spec.Kind
		if t.Spec.Kind == model.KindChannel && authz.Decide(u, s.rolesOf(u), authz.ActUseTemplate, authz.Object{Template: t}).Allowed {
			req.template = t.Name
		}
	}
	// The network policy is all that keeps its pod from the person's other
	// apps and the cluster, whatever its template says of a login.
	if res, err := s.policy.Get(ctx); err != nil {
		return model.Channel{}, nil, problem.Internal("read NetworkPolicy probe result", err)
	} else if res.State != netprobe.Enforced {
		return model.Channel{}, nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgChannelNoNetworkPolicy))
	}
	if req.template == "" {
		return model.Channel{}, nil, problem.New(http.StatusForbidden, reasons.Msg(reasons.MsgChannelUnavailable))
	}
	if s.cfg.Agent.Person == nil {
		// The person's own key is a secret of theirs, which no channel's pod gets.
		switch st, err := s.agentStatus(ctx); {
		case err != nil:
			return model.Channel{}, nil, err
		case st.Mode == model.AgentModeOwn:
			return model.Channel{}, nil, problem.New(http.StatusConflict, reasons.Msg(reasons.MsgChannelOwnKey))
		}
	}
	_, req.displayName, _ = strings.Cut(place, "/")
	req.displayName = "Slack " + req.displayName
	app, err := s.prepare(ctx, u, req)
	if err != nil {
		return model.Channel{}, nil, err
	}
	ch, err := s.db.Channels().Ensure(ctx, app.Namespace, u.ID, place, time.Now())
	if err != nil {
		return ch, nil, problem.Internal("make a channel", err)
	}
	// Only a controller that gives the app the channel's volume, and not
	// the person's home, makes that volume.
	if !ch.Ready() {
		return ch, nil, nil
	}
	have, err := s.db.Apps().List(ctx, u.ID, false)
	if err != nil {
		return ch, nil, problem.Internal("list apps", err)
	}
	for i := range have {
		a := &have[i]
		if a.Owner != u.ID || a.Channel != ch.ID || kinds[a.Template] != model.KindChannel {
			continue
		}
		if a.StoppedByAdmin {
			return ch, a, problem.Reason(http.StatusConflict, reasons.StoppedByAdmin)
		}
		if a.Paused {
			a, err = s.setPaused(ctx, a, false)
			return ch, a, err
		}
		if a.Status.Phase == "Failed" && a.Status.ObservedVersion >= a.Version {
			return ch, a, notStarted(a)
		}
		return ch, a, nil
	}
	actor := authn.Actor(ctx)
	actor.Channel = ch.ID
	made, err := s.insert(ctx, actor, u, app, store.AppExtras{})
	var taken nameTaken
	if errors.As(err, &taken) {
		// The app of a closed channel, on its way out, or one of theirs.
		req.displayName += " " + ch.ID[len(ch.ID)-6:]
		if app, err = s.prepare(ctx, u, req); err == nil {
			made, err = s.insert(ctx, actor, u, app, store.AppExtras{})
		}
	}
	return ch, made, err
}

// notStarted is why app failed, by the step that did.
func notStarted(app *model.App) error {
	for _, st := range steps(app.Status.Conditions) {
		if st.Status == "False" && st.Title != "" {
			return problem.New(http.StatusConflict, st.Title)
		}
	}
	return problem.New(http.StatusConflict, reasons.Msg(reasons.MsgChannelSlow))
}
