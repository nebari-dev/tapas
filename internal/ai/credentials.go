package ai

import (
	"context"

	"github.com/nebari-dev/javo/internal/ai/provider"
)

// Credentials gives the credential a platform feature calls the model with
// in person mode: the person's token, the tag headers and their models.
// A person whose access is off is an error wrapping provider.ErrAccessOff,
// one an admin blocked provider.ErrAccessBlocked.
type Credentials interface {
	// feature is the calling feature's name; it becomes the agent tag.
	For(ctx context.Context, feature string) (provider.Credential, error)
}

// NoBudget limits nothing: in person mode the pack's spend limit does.
type NoBudget struct{}

func (NoBudget) Reserve(ctx context.Context, person string, tokens int) (func(actual int), error) {
	return func(int) {}, nil
}
