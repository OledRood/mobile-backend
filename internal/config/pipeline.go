package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

type Pipeline struct {
	BrokerURL      string
	BrokerCAFile   string
	BrokerCertFile string
	BrokerKeyFile  string
	Concurrency    int
	Prefetch       int
	Timeout        time.Duration
	Lease          time.Duration
	Retention      time.Duration
	CleanupGrace   time.Duration
	CleanupPeriod  time.Duration
	RetryBase      time.Duration
}

func EnvInt(name string, fallback, minimum, maximum int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	n, err := strconv.Atoi(value)
	if err != nil || n < minimum || n > maximum {
		return 0, fmt.Errorf("%s must be between %d and %d", name, minimum, maximum)
	}
	return n, nil
}

func LoadPipeline() (Pipeline, error) {
	cfg := Pipeline{
		BrokerURL:      os.Getenv("BROKER_URL"),
		BrokerCAFile:   os.Getenv("BROKER_CA_FILE"),
		BrokerCertFile: os.Getenv("BROKER_CERT_FILE"),
		BrokerKeyFile:  os.Getenv("BROKER_KEY_FILE"),
	}
	duration := func(dst *time.Duration, name string, fallback, minimum, maximum int) error {
		n, err := EnvInt(name, fallback, minimum, maximum)
		*dst = time.Duration(n) * time.Second
		return err
	}
	var err error
	if cfg.Concurrency, err = EnvInt("WORKER_CONCURRENCY", 1, 1, 4); err != nil {
		return cfg, err
	}
	if cfg.Prefetch, err = EnvInt("WORKER_PREFETCH", 1, 1, 16); err != nil {
		return cfg, err
	}
	for _, d := range []struct {
		dst                        *time.Duration
		name                       string
		fallback, minimum, maximum int
	}{
		{&cfg.Timeout, "JOB_TIMEOUT_SECONDS", 60, 1, 600},
		{&cfg.Lease, "JOB_LEASE_SECONDS", 90, 2, 900},
		{&cfg.Retention, "STAGING_RETENTION_SECONDS", 86400, 1, 604800},
		{&cfg.CleanupGrace, "CLEANUP_GRACE_SECONDS", 600, 1, 604800},
		{&cfg.CleanupPeriod, "CLEANUP_INTERVAL_SECONDS", 5, 1, 600},
		{&cfg.RetryBase, "JOB_RETRY_BASE_SECONDS", 2, 1, 15},
	} {
		if err := duration(d.dst, d.name, d.fallback, d.minimum, d.maximum); err != nil {
			return cfg, err
		}
	}
	if cfg.Lease < cfg.Timeout+time.Second {
		return cfg, fmt.Errorf("JOB_LEASE_SECONDS must exceed JOB_TIMEOUT_SECONDS")
	}
	return cfg, nil
}
