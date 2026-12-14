package model

import (
	"slices"
	"testing"
)

// Only a model an agent may use takes images, in the order of the models.
func TestAgentImageModels(t *testing.T) {
	models := AgentModels("a/vision", []string{"b/text", "c/vision"})
	got := AgentImageModels(models, []string{"c/vision", "a/vision", "d/not-allowed", ""})
	if want := []string{"a/vision", "c/vision"}; !slices.Equal(got, want) {
		t.Fatalf("image models %v, want %v", got, want)
	}
	if got := AgentImageModels(models, nil); got != nil {
		t.Fatalf("no image models: %v", got)
	}
	if got := AgentImageModels(nil, []string{"a/vision"}); got != nil {
		t.Fatalf("no agent model: %v", got)
	}
}
