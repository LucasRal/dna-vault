package main

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// config holds every setting of the lab service, read from the environment.
type config struct {
	APIURL           string        // where the platform's API is, such as http://api:8080
	LabToken         string        // the lab's bearer token on the platform
	OperatorPassword string        // the password of the operator page
	VaultDir         string        // the folder that holds the sequences
	CodecPath        string        // the codec program; "codec" finds it on the PATH
	ListenAddr       string        // where the operator page listens
	PollInterval     time.Duration // how often the lab asks the platform for work
	PrintDuration    time.Duration // how long a simulated print lasts; 0: none
}

// loadConfig builds a config from a function that returns the value of a
// variable. The program passes os.Getenv; tests pass a map.
//
// Notice the direction of the one address in here: the LAB knows where the
// platform is (API_URL). The platform has no matching setting for the lab.
func loadConfig(getenv func(string) string) (config, error) {
	cfg := config{
		APIURL:           getenv("API_URL"),
		LabToken:         getenv("LAB_TOKEN"),
		OperatorPassword: getenv("OPERATOR_PASSWORD"),
		VaultDir:         valueOr(getenv("VAULT_DIR"), "/vault"),
		CodecPath:        valueOr(getenv("CODEC_PATH"), "codec"),
		ListenAddr:       valueOr(getenv("LISTEN_ADDR"), ":8090"),
	}

	var missing []string
	for _, setting := range []struct{ name, value string }{
		{"API_URL", cfg.APIURL},
		{"LAB_TOKEN", cfg.LabToken},
		{"OPERATOR_PASSWORD", cfg.OperatorPassword},
	} {
		if setting.value == "" {
			missing = append(missing, setting.name)
		}
	}
	if len(missing) > 0 {
		// Names only, never values: a secret must not end up in a log.
		return config{}, errors.New("missing environment variables: " + strings.Join(missing, ", "))
	}

	parsed, err := url.Parse(cfg.APIURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return config{}, fmt.Errorf("API_URL must look like http://host:port, got %q", cfg.APIURL)
	}

	interval, err := time.ParseDuration(valueOr(getenv("LAB_POLL_INTERVAL"), "3s"))
	if err != nil || interval <= 0 {
		return config{}, fmt.Errorf("LAB_POLL_INTERVAL must be a duration above 0 such as 3s, got %q", getenv("LAB_POLL_INTERVAL"))
	}
	cfg.PollInterval = interval

	// How long a write is made to last, to simulate a synthesis machine.
	// Zero (the default) means no simulation. A minute at most: a decision
	// has a time limit, and the print must end well inside it.
	printing, err := time.ParseDuration(valueOr(getenv("LAB_PRINT_DURATION"), "0s"))
	if err != nil || printing < 0 || printing > time.Minute {
		return config{}, fmt.Errorf("LAB_PRINT_DURATION must be a duration from 0s to 1m such as 6s, got %q", getenv("LAB_PRINT_DURATION"))
	}
	cfg.PrintDuration = printing

	return cfg, nil
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
