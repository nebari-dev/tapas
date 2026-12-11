package podcmd

import (
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/nebari-dev/javo/internal/agenthelper"
)

// The helper takes the run from --run and the attempt from its pod's name,
// which the controller gives it through the downward API; an app's helper
// has neither. A run without a pod name, or a bad gateway URL, stops it.
func TestAgentHelperConfigNamesTheRunAndAttempt(t *testing.T) {
	good := map[string]string{"JAVO_API_URL": "http://gateway.javo:8080", "JAVO_TOKEN": "tok"}
	bad := map[string]string{"JAVO_URL": "not a url"}
	tests := []struct {
		name        string
		env         map[string]string
		run         string
		pod         string
		wantRun     string
		wantAttempt string
		wantErr     string
	}{
		{"a job's run", good, "run-1", "job-pod-abc", "run-1", "job-pod-abc", ""},
		{"an app", good, "", "app-pod-xyz", "", "app-pod-xyz", ""},
		{"an app without a pod name", good, "", "", "", "", ""},
		{"a run without a pod name", good, "run-1", "", "", "", agenthelper.PodNameEnv},
		{"a bad gateway URL", bad, "run-1", "job-pod-abc", "", "", "not a url"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			env := map[string]string{agenthelper.PodNameEnv: tt.pod}
			for k, v := range tt.env {
				env[k] = v
			}
			c, err := helperConfig(func(k string) string { return env[k] }, tt.run)
			if tt.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("error %v, want one naming %q", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if c.Run != tt.wantRun || c.Attempt != tt.wantAttempt || c.Token != "tok" || c.API.String() != "http://gateway.javo:8080" {
				t.Fatalf("config %+v", c)
			}
		})
	}
}

// The sidecar is started with --run (default none) and the pod's name in
// TAPAS_POD_NAME.
func TestAgentHelperFlagsAndPodName(t *testing.T) {
	cmd := NewAgentHelper()
	tests := []struct {
		name, got, want string
	}{
		{"--run default", defaultOf(t, cmd, "run"), ""},
		{"--socket default", defaultOf(t, cmd, "socket"), ""},
		{"--listen default", defaultOf(t, cmd, "listen"), "127.0.0.1:7690"},
		{"pod name variable", agenthelper.PodNameEnv, "TAPAS_POD_NAME"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.got != tt.want {
				t.Errorf("%q, want %q", tt.got, tt.want)
			}
		})
	}
}

// defaultOf is a flag's default, failing the test when there is no flag.
func defaultOf(t *testing.T, cmd *cobra.Command, name string) string {
	t.Helper()
	f := cmd.Flags().Lookup(name)
	if f == nil {
		t.Fatalf("no --%s", name)
	}
	return f.DefValue
}
