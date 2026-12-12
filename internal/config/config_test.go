package config

import (
	"strings"
	"testing"
	"time"
)

func TestFromEnv(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		want    func(t *testing.T, c Config)
		wantErr []string // substrings the error must contain; nil means success
	}{
		{
			name: "defaults when nothing is set",
			env:  nil,
			want: func(t *testing.T, c Config) {
				if c.RuntimeDBURL != DefaultRuntimeDBURL || c.ToolDBURL != DefaultToolDBURL {
					t.Errorf("urls = %q, %q; want the defaults", c.RuntimeDBURL, c.ToolDBURL)
				}
				if c.Lease != DefaultLease || c.Heartbeat != DefaultHeartbeat {
					t.Errorf("lease, heartbeat = %s, %s; want %s, %s", c.Lease, c.Heartbeat, DefaultLease, DefaultHeartbeat)
				}
				if c.WorkerID == "" {
					t.Error("default worker ID is empty")
				}
			},
		},
		{
			name: "every value overridden",
			env: map[string]string{
				EnvRuntimeDBURL: "postgres://u:p@db:5000/rt",
				EnvToolDBURL:    "postgresql://u:p@tool:5001/tools",
				EnvWorkerID:     "w-7",
				EnvLease:        "30s",
				EnvHeartbeat:    "10s",
			},
			want: func(t *testing.T, c Config) {
				want := Config{
					RuntimeDBURL: "postgres://u:p@db:5000/rt",
					ToolDBURL:    "postgresql://u:p@tool:5001/tools",
					WorkerID:     "w-7",
					Lease:        30 * time.Second,
					Heartbeat:    10 * time.Second,
				}
				if c != want {
					t.Errorf("got %+v, want %+v", c, want)
				}
			},
		},
		{
			name: "blank values count as unset",
			env:  map[string]string{EnvWorkerID: "   ", EnvLease: ""},
			want: func(t *testing.T, c Config) {
				if strings.TrimSpace(c.WorkerID) == "" || c.Lease != DefaultLease {
					t.Errorf("got worker %q lease %s; want the defaults", c.WorkerID, c.Lease)
				}
			},
		},
		{
			name: "heartbeat of exactly a third of the lease is allowed",
			env:  map[string]string{EnvLease: "9s", EnvHeartbeat: "3s"},
			want: func(t *testing.T, c Config) {
				if c.Heartbeat != 3*time.Second {
					t.Errorf("heartbeat = %s", c.Heartbeat)
				}
			},
		},
		{
			name:    "heartbeat longer than a third of the lease",
			env:     map[string]string{EnvLease: "9s", EnvHeartbeat: "3001ms"},
			wantErr: []string{EnvHeartbeat, "a third of"},
		},
		{
			name:    "unparseable duration",
			env:     map[string]string{EnvLease: "fifteen"},
			wantErr: []string{EnvLease},
		},
		{
			name:    "non-positive durations",
			env:     map[string]string{EnvLease: "0s", EnvHeartbeat: "-1s"},
			wantErr: []string{EnvLease + ": must be positive", EnvHeartbeat + ": must be positive"},
		},
		{
			name:    "wrong scheme",
			env:     map[string]string{EnvRuntimeDBURL: "mysql://u:p@db:3306/rt"},
			wantErr: []string{EnvRuntimeDBURL, "scheme"},
		},
		{
			name:    "missing database name",
			env:     map[string]string{EnvToolDBURL: "postgres://u:p@tool:5001/"},
			wantErr: []string{EnvToolDBURL, "database name"},
		},
		{
			name:    "every problem is reported at once",
			env:     map[string]string{EnvRuntimeDBURL: "http://x/y", EnvToolDBURL: "postgres:///nohost", EnvLease: "1s", EnvHeartbeat: "1s"},
			wantErr: []string{EnvRuntimeDBURL, EnvToolDBURL, EnvHeartbeat},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := FromEnv(func(k string) string { return tc.env[k] })
			if tc.wantErr != nil {
				if err == nil {
					t.Fatalf("got %+v, want an error", got)
				}
				for _, s := range tc.wantErr {
					if !strings.Contains(err.Error(), s) {
						t.Errorf("error %q does not mention %q", err, s)
					}
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			tc.want(t, got)
		})
	}
}
