package servercmd

import (
	"slices"
	"testing"

	"github.com/spf13/pflag"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/nebari-dev/javo/internal/config"
	"github.com/nebari-dev/javo/internal/pixienv"
)

func TestPublicURLIsTheUIHostElseThePublicHost(t *testing.T) {
	for _, tc := range []struct {
		urls       config.URLs
		publicHost string
		want       string
	}{
		{config.URLs{UIHost: "javo.example.com"}, "ignored.example.com", "https://javo.example.com"},
		{config.URLs{UIHost: "javo.localhost:8080", Scheme: "http"}, "", "http://javo.localhost:8080"},
		{config.URLs{}, "javo.example.org", "https://javo.example.org"},
		{config.URLs{}, "", ""},
	} {
		if got := publicURL(tc.urls, tc.publicHost); got != tc.want {
			t.Errorf("publicURL(%+v, %q) = %q, want %q", tc.urls, tc.publicHost, got, tc.want)
		}
	}
}

// The chart always passes --egress-deny-cidrs, so an empty value must deny
// nothing rather than fall back to the default.
func TestEgressDenyDefaultsToCloudMetadataAndCanBeEmptied(t *testing.T) {
	parse := func(args ...string) []string {
		var o controllerOptions
		f := pflag.NewFlagSet("controller", pflag.ContinueOnError)
		o.register(f)
		if err := f.Parse(args); err != nil {
			t.Fatal(err)
		}
		return o.egressDeny
	}
	if got := parse(); !slices.Equal(got, []string{"169.254.169.254/32", "fd00:ec2::254/128", "fd20:ce::254/128", "100.100.100.200/32", "168.63.129.16/32"}) {
		t.Errorf("default = %v", got)
	}
	if got := parse("--egress-deny-cidrs="); len(got) != 0 {
		t.Errorf("empty flag = %v, want none", got)
	}
}

func TestEnvironmentOptionsFollowTheConfiguredLocation(t *testing.T) {
	eight := resource.MustParse("8Gi")
	for _, tc := range []struct {
		name      string
		cfg       config.EnvironmentsCfg
		wantLimit *resource.Quantity
		wantMir   pixienv.Mirror
	}{
		{"home keeps the environments in the home", config.EnvironmentsCfg{Location: config.EnvironmentsHome, Node: config.NodeEnvironments{SizeLimit: &eight}}, nil, pixienv.Mirror{}},
		{"an unset location keeps them in the home", config.EnvironmentsCfg{}, nil, pixienv.Mirror{}},
		{"node puts them on the node at the size limit", config.EnvironmentsCfg{Location: config.EnvironmentsNode, Node: config.NodeEnvironments{SizeLimit: &eight}}, &eight, pixienv.Mirror{}},
		{"a mirror is passed through with its trust bundle", config.EnvironmentsCfg{Mirror: config.EnvironmentMirror{URL: "oci://m.ns.svc/x", TrustBundle: config.TrustBundle{ConfigMap: "cm", Key: "k"}}}, nil, pixienv.Mirror{URL: "oci://m.ns.svc/x", ConfigMap: "cm", Key: "k"}},
		{"a mirror's auth Secret is passed through", config.EnvironmentsCfg{Mirror: config.EnvironmentMirror{URL: "oci://m.ns.svc/x", AuthSecret: "mirror-auth"}}, nil, pixienv.Mirror{URL: "oci://m.ns.svc/x", AuthSecret: "mirror-auth"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if m := environmentOptions(tc.cfg).Mirror; m != tc.wantMir {
				t.Fatalf("Mirror = %+v, want %+v", m, tc.wantMir)
			}
			got := environmentOptions(tc.cfg).EnvsLimit
			switch {
			case tc.wantLimit == nil && got != nil:
				t.Fatalf("EnvsLimit = %v, want nil", got)
			case tc.wantLimit != nil && (got == nil || got.Cmp(*tc.wantLimit) != 0):
				t.Fatalf("EnvsLimit = %v, want %v", got, tc.wantLimit)
			case got != nil && got == tc.cfg.Node.SizeLimit:
				t.Fatal("EnvsLimit shares the configured quantity, want a copy")
			}
		})
	}
}

// A pod can mount only a Secret of its own namespace, so the mirror's auth
// Secret is copied into every namespace along with the image's pull
// secrets; once, even when it is also a pull secret.
func TestTheMirrorsAuthSecretIsCopiedWithThePullSecrets(t *testing.T) {
	mirror := config.EnvironmentMirror{URL: "oci://m.ns.svc/x", AuthSecret: "mirror-auth"}
	for _, tc := range []struct {
		name string
		pull []string
		m    config.EnvironmentMirror
		want []string
	}{
		{"neither", nil, config.EnvironmentMirror{}, nil},
		{"pull secrets only", []string{"ghcr"}, config.EnvironmentMirror{URL: "oci://m.ns.svc/x"}, []string{"ghcr"}},
		{"the auth Secret only", nil, mirror, []string{"mirror-auth"}},
		{"both", []string{"ghcr"}, mirror, []string{"ghcr", "mirror-auth"}},
		{"the same name", []string{"mirror-auth"}, mirror, []string{"mirror-auth"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := copiedSecrets(tc.pull, tc.m); !slices.Equal(got, tc.want) {
				t.Fatalf("copiedSecrets = %v, want %v", got, tc.want)
			}
		})
	}
}

// Only a mirror the admin runs in the cluster, in a namespace pods may
// reach, names one.
func TestTheMirrorsNamespaceIsReadFromItsAddress(t *testing.T) {
	allowed := []string{"mirror"}
	for address, want := range map[string]string{
		"oci://conda.mirror.svc/channels/conda-forge":             "mirror",
		"https://conda.mirror.svc.cluster.local:8443/conda-forge": "mirror",
		"oci://conda.other.svc/channels":                          "",
		"https://conda.mirror.example.com/conda-forge":            "",
		"": "",
	} {
		if got := mirrorNamespace(address, allowed); got != want {
			t.Errorf("%s: %q, want %q", address, got, want)
		}
	}
}
