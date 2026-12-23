//go:build !local

package servercmd

import (
	"time"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/controller/gapsync"
	"github.com/nebari-dev/javo/internal/controller/loop"
	"github.com/nebari-dev/javo/internal/store"
)

// gapSyncer files gap reports as GitHub issues and announces them in Slack
// while Report a gap is on and a repository or a channel is set; nil
// otherwise. It runs on the leader only (the manager's default).
func gapSyncer(common *commonFlags, platform config.Platform, db *store.Store) loop.Part {
	g := platform.GapReports
	if !g.IsEnabled() || g.GitHub.Repository == "" && g.Slack.Channel == "" {
		return nil
	}
	return gapsync.New(gapsync.Config{Store: db, GitHub: g.GitHub, Slack: g.Slack, PublicURL: publicURL(platform.URLs, common.publicHost), BrandName: platform.Branding.Name,
		Retention: time.Duration(g.Retention.ClosedDays) * 24 * time.Hour})
}
