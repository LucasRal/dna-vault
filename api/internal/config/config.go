// Package config reads the settings of the API from environment variables.
// Nothing is read from files: the same image runs anywhere, configured from
// outside.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Config holds every setting the API needs.
//
// GO: a struct is a group of named fields. Field names start with a capital
// letter so other packages can read them.
type Config struct {
	ListenAddr     string // where the HTTP server listens, such as ":8080"
	DatabaseURL    string // postgres://user:password@host:port/database
	S3Endpoint     string // the object store, such as http://objectstore:8333
	S3Region       string // any value the object store accepts
	S3Bucket       string // the bucket that holds uploads and designs
	S3AccessKey    string
	S3SecretKey    string
	CustomerToken  string // the bearer token of the demo customer
	LabToken       string // the bearer token the lab presents on /lab endpoints
	MaxUploadBytes int64  // uploads larger than this are refused

	// Who may use the customer routes.
	//   "token"  whoever presents CUSTOMER_TOKEN; every file belongs to "demo".
	//   "oidc"   signed-in users: each request carries the user's own access
	//            token, checked here, and each user has their own files.
	AuthMode        string
	OIDCIssuer      string // the provider's public address, as written in tokens
	OIDCInternalURL string // where the API reaches the provider, if different
	OIDCAudience    string // the project's id: tokens must be issued for it
}

// Load builds a Config from a function that returns the value of a variable
// ("" when it is not set). The program passes os.Getenv; tests pass a map.
//
// GO (errors): a function that can fail returns two values, the result and an
// error. There are no exceptions. `error` is an ordinary value: nil means "it
// worked". The caller is expected to check it right away:
//
//	cfg, err := config.Load(os.Getenv)
//	if err != nil { ... }
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		ListenAddr:    valueOr(getenv("LISTEN_ADDR"), ":8080"),
		DatabaseURL:   getenv("DATABASE_URL"),
		S3Endpoint:    getenv("S3_ENDPOINT"),
		S3Region:      valueOr(getenv("S3_REGION"), "us-east-1"),
		S3Bucket:      getenv("S3_BUCKET"),
		S3AccessKey:   getenv("S3_ACCESS_KEY"),
		S3SecretKey:   getenv("S3_SECRET_KEY"),
		CustomerToken: getenv("CUSTOMER_TOKEN"),
		// The one thing the platform holds about the lab: a secret to CHECK
		// on requests the lab makes. There is deliberately no address of the
		// lab here or anywhere else in this module (rule 2): the platform
		// cannot call what it cannot find. See rule2_test.go.
		LabToken: getenv("LAB_TOKEN"),

		AuthMode: valueOr(getenv("AUTH_MODE"), "token"),
		// No slash at the end: the issuer is compared with the token's "iss"
		// character for character.
		OIDCIssuer:      strings.TrimRight(getenv("OIDC_ISSUER"), "/"),
		OIDCInternalURL: strings.TrimRight(getenv("OIDC_INTERNAL_URL"), "/"),
		OIDCAudience:    getenv("ZITADEL_PROJECT_ID"),
	}
	// A typo must stop the start-up. Falling back to "token" would quietly
	// open the routes to the shared token when sign-in was wanted.
	if cfg.AuthMode != "token" && cfg.AuthMode != "oidc" {
		return Config{}, fmt.Errorf("AUTH_MODE must be token or oidc, got %q", cfg.AuthMode)
	}

	// Collect every missing setting, so one run reports them all.
	required := []struct{ name, value string }{
		{"DATABASE_URL", cfg.DatabaseURL},
		{"S3_ENDPOINT", cfg.S3Endpoint},
		{"S3_BUCKET", cfg.S3Bucket},
		{"S3_ACCESS_KEY", cfg.S3AccessKey},
		{"S3_SECRET_KEY", cfg.S3SecretKey},
		{"CUSTOMER_TOKEN", cfg.CustomerToken},
		{"LAB_TOKEN", cfg.LabToken},
	}
	if cfg.AuthMode == "oidc" {
		required = append(required,
			struct{ name, value string }{"OIDC_ISSUER", cfg.OIDCIssuer},
			struct{ name, value string }{"ZITADEL_PROJECT_ID", cfg.OIDCAudience},
		)
	}
	var missing []string
	for _, setting := range required {
		if setting.value == "" {
			missing = append(missing, setting.name)
		}
	}
	if len(missing) > 0 {
		// errors.New makes an error from a message. The names are listed,
		// never the values: a secret must not end up in a log.
		return Config{}, errors.New("missing environment variables: " + strings.Join(missing, ", "))
	}
	// Two doors, two keys. With one shared secret, a customer could claim
	// lab jobs and the lab could list customers' packages.
	if cfg.LabToken == cfg.CustomerToken {
		return Config{}, errors.New("LAB_TOKEN must be different from CUSTOMER_TOKEN")
	}

	megabytes, err := strconv.ParseInt(valueOr(getenv("MAX_UPLOAD_MB"), "5"), 10, 64)
	if err != nil || megabytes <= 0 {
		// fmt.Errorf builds an error like Printf builds a string.
		return Config{}, fmt.Errorf("MAX_UPLOAD_MB must be a whole number above 0, got %q", getenv("MAX_UPLOAD_MB"))
	}
	cfg.MaxUploadBytes = megabytes * 1024 * 1024

	return cfg, nil
}

// WorkerConfig holds every setting the codec worker needs. It shares the
// database and object store settings with the API and adds its own.
type WorkerConfig struct {
	DatabaseURL  string
	S3Endpoint   string
	S3Region     string
	S3Bucket     string
	S3AccessKey  string
	S3SecretKey  string
	CodecPath    string        // the codec program; "codec" finds it on the PATH
	CodecTimeout time.Duration // the longest one codec run may take
	PollInterval time.Duration // how often to look for work
	StaleAfter   time.Duration // a claim older than this is abandoned
	RestoreTTL   time.Duration // how long a restored file waits to be downloaded
	// How long a failed package keeps its files before they are deleted.
	FailedRetention time.Duration
	MaxAttempts     int    // a job abandoned this many times fails
	WorkerName      string // written on claimed jobs
}

// LoadWorker builds a WorkerConfig the same way Load does for the API.
// Durations are written like "1s", "5m" or "2m30s".
func LoadWorker(getenv func(string) string) (WorkerConfig, error) {
	cfg := WorkerConfig{
		DatabaseURL: getenv("DATABASE_URL"),
		S3Endpoint:  getenv("S3_ENDPOINT"),
		S3Region:    valueOr(getenv("S3_REGION"), "us-east-1"),
		S3Bucket:    getenv("S3_BUCKET"),
		S3AccessKey: getenv("S3_ACCESS_KEY"),
		S3SecretKey: getenv("S3_SECRET_KEY"),
		CodecPath:   valueOr(getenv("CODEC_PATH"), "codec"),
		MaxAttempts: 3,
		WorkerName:  valueOr(getenv("WORKER_NAME"), "worker"),
	}

	required := []struct{ name, value string }{
		{"DATABASE_URL", cfg.DatabaseURL},
		{"S3_ENDPOINT", cfg.S3Endpoint},
		{"S3_BUCKET", cfg.S3Bucket},
		{"S3_ACCESS_KEY", cfg.S3AccessKey},
		{"S3_SECRET_KEY", cfg.S3SecretKey},
	}
	var missing []string
	for _, setting := range required {
		if setting.value == "" {
			missing = append(missing, setting.name)
		}
	}
	if len(missing) > 0 {
		return WorkerConfig{}, errors.New("missing environment variables: " + strings.Join(missing, ", "))
	}

	// GO: a slice of structs, each holding a POINTER to the field to fill.
	// The loop then writes through the pointer, so three near-identical
	// blocks become one.
	durations := []struct {
		name, fallback string
		target         *time.Duration
	}{
		{"CODEC_TIMEOUT", "2m", &cfg.CodecTimeout},
		{"POLL_INTERVAL", "1s", &cfg.PollInterval},
		{"STALE_AFTER", "5m", &cfg.StaleAfter},
		{"RESTORE_TTL", "1h", &cfg.RestoreTTL},
		{"FAILED_RETENTION", "24h", &cfg.FailedRetention},
	}
	for _, d := range durations {
		value, err := time.ParseDuration(valueOr(getenv(d.name), d.fallback))
		if err != nil || value <= 0 {
			return WorkerConfig{}, fmt.Errorf("%s must be a duration above 0 such as 30s or 5m, got %q", d.name, getenv(d.name))
		}
		*d.target = value
	}

	return cfg, nil
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
