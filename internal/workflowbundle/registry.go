package workflowbundle

import (
	"context"
	"fmt"
	"os"
	"strings"

	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/retry"
)

// Registry is the OCI registry published workflows go to: the workflow
// name of publisher is the repository Base/<publisher>/<name>.
type Registry struct {
	// Base is host[:port]/path, such as ghcr.io/example/tapas-workflows.
	Base string
	// Open is the repository to push to or pull from.
	Open func(ctx context.Context, repository string) (oras.Target, error)
}

// Configured says whether there is a registry to publish to.
func (r Registry) Configured() bool { return r.Base != "" && r.Open != nil }

// Repository is where the publisher's workflow name is pushed.
func (r Registry) Repository(publisher, name string) string {
	return strings.TrimSuffix(r.Base, "/") + "/" + publisher + "/" + name
}

// Remote is a Registry at base on the network. authFile, when set, is a
// Docker config.json (the .dockerconfigjson of a
// kubernetes.io/dockerconfigjson Secret) whose "auths" are the
// credentials; it is read on every Open, so a rotated Secret takes effect
// without a restart, and a credential helper it names is never run.
// plainHTTP is for a development registry only.
func Remote(base, authFile string, plainHTTP bool) Registry {
	return Registry{Base: base, Open: func(_ context.Context, repository string) (oras.Target, error) {
		repo, err := remote.NewRepository(repository)
		if err != nil {
			return nil, fmt.Errorf("workflow registry %s: %w", repository, err)
		}
		repo.PlainHTTP = plainHTTP
		client := &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache()}
		if authFile != "" {
			b, err := os.ReadFile(authFile)
			if err != nil {
				return nil, fmt.Errorf("workflow registry credentials: %w", err)
			}
			store, err := credentials.NewMemoryStoreFromDockerConfig(b)
			if err != nil {
				return nil, fmt.Errorf("workflow registry credentials %s: %w", authFile, err)
			}
			client.Credential = credentials.Credential(store)
		}
		repo.Client = client
		return repo, nil
	}}
}
