package gateway

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/gateway/authn"
)

// AnalyticsView is what GET /api/analytics answers; empty when the install
// has no analytics.
type AnalyticsView struct {
	URL       string `json:"url,omitempty" doc:"The Umami server the UI sends page views to. Empty: it sends none."`
	WebsiteID string `json:"websiteId,omitempty" doc:"The id of this install on that server."`
}

type analyticsOutput struct {
	Body AnalyticsView
}

// registerAnalytics adds GET /api/analytics. It needs no session, as the
// sign-in page is counted too, and holds nothing secret: every page view
// carries both values.
func registerAnalytics(api huma.API, c config.AnalyticsCfg) {
	var view AnalyticsView
	if c.On() {
		view = AnalyticsView{URL: c.Origin(), WebsiteID: c.WebsiteID}
	}
	huma.Register(api, huma.Operation{
		OperationID: "getAnalytics", Method: http.MethodGet, Path: "/api/analytics",
		Summary: "Where the UI sends page views", Tags: []string{"analytics"},
		Security: authn.NoSession,
	}, func(context.Context, *struct{}) (*analyticsOutput, error) {
		return &analyticsOutput{Body: view}, nil
	})
}
