//go:build local

package servercmd

import (
	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/controller/loop"
	"github.com/nebari-dev/javo/internal/store"
)

// gapSyncer is left out of a binary built with the tag local, with the
// GitHub and Slack clients it needs: refuseLeftOut refuses a config that
// sets a repository or a channel, so there is never one to run.
func gapSyncer(*commonFlags, config.Platform, *store.Store) loop.Part { return nil }
