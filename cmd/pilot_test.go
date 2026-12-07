package cmd

import (
	"testing"

	"github.com/francescobianco/opencola/config"
)

func TestParseArgs(t *testing.T) {
	tests := []struct {
		name string
		args []string
		want runOptions
	}{
		{
			name: "no args",
			args: nil,
			want: runOptions{},
		},
		{
			name: "single prompt",
			args: []string{"fix the bug"},
			want: runOptions{prompt: "fix the bug"},
		},
		{
			name: "multi word prompt",
			args: []string{"fix", "the", "bug"},
			want: runOptions{prompt: "fix the bug"},
		},
		{
			name: "flags plus prompt",
			args: []string{"--freebuff", "--continue", "--cwd", "/tmp/x", "add tests"},
			want: runOptions{freebuff: true, continueS: true, cwd: "/tmp/x", prompt: "add tests"},
		},
		{
			name: "deprecated --api is accepted and ignored",
			args: []string{"--api", "add tests"},
			want: runOptions{prompt: "add tests"},
		},
		{
			name: "version flag",
			args: []string{"-v"},
			want: runOptions{showVer: true},
		},
		{
			name: "help flag",
			args: []string{"--help"},
			want: runOptions{showHelp: true},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseArgs(tt.args)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseArgsRejectsUnknownFlag(t *testing.T) {
	if _, err := parseArgs([]string{"--bogus"}); err == nil {
		t.Fatal("expected error for unknown flag")
	}
}

func TestParseArgsCwdRequiresValue(t *testing.T) {
	if _, err := parseArgs([]string{"--cwd"}); err == nil {
		t.Fatal("expected error for --cwd without value")
	}
}

func TestParseFreebuffModel(t *testing.T) {
	data := []byte(`{
  "mode": "DEFAULT",
  "adsEnabled": true,
  "freebuffModel": "deepseek/deepseek-v4-flash"
}`)

	if got := parseFreebuffModel(data); got != "deepseek/deepseek-v4-flash" {
		t.Fatalf("got %q, want %q", got, "deepseek/deepseek-v4-flash")
	}
}

func TestParseFreebuffModelEmpty(t *testing.T) {
	if got := parseFreebuffModel([]byte(`{}`)); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
	if got := parseFreebuffModel([]byte(`not json`)); got != "" {
		t.Fatalf("got %q, want empty", got)
	}
}
func TestLocalEndpointFromEnv(t *testing.T) {
	if got := localEndpointFromEnv(&config.EnvConfig{}); got != nil {
		t.Fatalf("empty base URL: got %+v, want nil", got)
	}
	if got := localEndpointFromEnv(&config.EnvConfig{BaseURL: "https://opencode.ai/zen/v1/"}); got != nil {
		t.Fatalf("built-in remote profile: got %+v, want nil", got)
	}
	got := localEndpointFromEnv(&config.EnvConfig{BaseURL: " http://localhost:9090/v1/ ", Model: "qwen", APIKey: "k"})
	if got == nil || got.Provider != localProviderSlug || got.BaseURL != "http://localhost:9090/v1" || got.Model != "qwen" || got.APIKey != "k" {
		t.Fatalf("custom endpoint: got %+v", got)
	}
	got = localEndpointFromEnv(&config.EnvConfig{BaseURL: "http://127.0.0.1:8080/v1", APIKey: "remote-key"})
	if got == nil || got.Provider != "llamacpp" || got.APIKey != "" {
		t.Fatalf("known local engine: got %+v", got)
	}
}
