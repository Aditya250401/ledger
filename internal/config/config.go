// Package config loads worker and tool settings from the environment.
//
// Every setting has a default that matches the local development setup, so a
// worker started with no environment at all talks to the containers that
// `make up` starts. Validation happens once, at load time, so a bad setting
// stops the process before it touches a database.
package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

// Environment variable names.
const (
	EnvRuntimeDBURL = "LEDGER_RUNTIME_DB_URL"
	EnvToolDBURL    = "LEDGER_TOOL_DB_URL"
	EnvWorkerID     = "LEDGER_WORKER_ID"
	EnvLease        = "LEDGER_LEASE"
	EnvHeartbeat    = "LEDGER_HEARTBEAT"
)

// Defaults for local development. The ports match compose.yaml and stay clear
// of 5432, which a locally installed Postgres usually holds.
const (
	DefaultRuntimeDBURL = "postgres://ledger:ledger@127.0.0.1:55432/ledger?sslmode=disable"
	DefaultToolDBURL    = "postgres://ledger:ledger@127.0.0.1:55433/toolsim?sslmode=disable"
	DefaultLease        = 15 * time.Second
	DefaultHeartbeat    = 5 * time.Second
)

// Config is the validated configuration of one worker process.
type Config struct {
	// RuntimeDBURL points at the database that holds workflows, the journal
	// and leases.
	RuntimeDBURL string
	// ToolDBURL points at the simulated tool's database, which is the ground
	// truth the checker reads.
	ToolDBURL string
	// WorkerID names this process in lease rows and takeover records.
	WorkerID string
	// Lease is how long a claimed workflow stays owned without a heartbeat.
	Lease time.Duration
	// Heartbeat is how often the worker renews the leases it holds.
	Heartbeat time.Duration
}

// Load reads the configuration from the process environment.
func Load() (Config, error) {
	return FromEnv(os.Getenv)
}

// FromEnv reads the configuration through getenv, so tests can supply any
// environment. An empty value counts as unset and takes the default.
func FromEnv(getenv func(string) string) (Config, error) {
	cfg := Config{
		RuntimeDBURL: DefaultRuntimeDBURL,
		ToolDBURL:    DefaultToolDBURL,
		WorkerID:     defaultWorkerID(),
		Lease:        DefaultLease,
		Heartbeat:    DefaultHeartbeat,
	}

	var errs []error
	setString := func(name string, dst *string) {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			*dst = v
		}
	}
	setDuration := func(name string, dst *time.Duration) {
		v := strings.TrimSpace(getenv(name))
		if v == "" {
			return
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
			return
		}
		*dst = d
	}

	setString(EnvRuntimeDBURL, &cfg.RuntimeDBURL)
	setString(EnvToolDBURL, &cfg.ToolDBURL)
	setString(EnvWorkerID, &cfg.WorkerID)
	setDuration(EnvLease, &cfg.Lease)
	setDuration(EnvHeartbeat, &cfg.Heartbeat)

	if err := errors.Join(errs...); err != nil {
		return Config{}, err
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

// Validate reports every problem with the configuration at once.
func (c Config) Validate() error {
	var errs []error
	if err := checkPostgresURL(c.RuntimeDBURL); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvRuntimeDBURL, err))
	}
	if err := checkPostgresURL(c.ToolDBURL); err != nil {
		errs = append(errs, fmt.Errorf("%s: %w", EnvToolDBURL, err))
	}
	if c.WorkerID == "" {
		errs = append(errs, fmt.Errorf("%s: must not be empty", EnvWorkerID))
	}
	if c.Lease <= 0 {
		errs = append(errs, fmt.Errorf("%s: must be positive, got %s", EnvLease, c.Lease))
	}
	if c.Heartbeat <= 0 {
		errs = append(errs, fmt.Errorf("%s: must be positive, got %s", EnvHeartbeat, c.Heartbeat))
	}
	// A lease must survive two missed heartbeats. If the heartbeat interval
	// were longer than a third of the lease, one slow renewal plus one network
	// hiccup would let the lease expire under a healthy worker, and another
	// worker would take the workflow over for no reason.
	if c.Lease > 0 && c.Heartbeat > 0 && 3*c.Heartbeat > c.Lease {
		errs = append(errs, fmt.Errorf("%s (%s) must be at most a third of %s (%s)",
			EnvHeartbeat, c.Heartbeat, EnvLease, c.Lease))
	}
	return errors.Join(errs...)
}

func checkPostgresURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return err
	}
	if u.Scheme != "postgres" && u.Scheme != "postgresql" {
		return fmt.Errorf("scheme must be postgres or postgresql, got %q", u.Scheme)
	}
	if u.Host == "" {
		return errors.New("missing host")
	}
	if strings.Trim(u.Path, "/") == "" {
		return errors.New("missing database name")
	}
	return nil
}

// defaultWorkerID is the host name plus the process ID, which is unique among
// the worker processes running on one machine at the same time.
func defaultWorkerID() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		host = "worker"
	}
	return fmt.Sprintf("%s-%d", host, os.Getpid())
}
