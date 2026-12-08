// Package config reads the settings of the API from environment variables.
// Nothing is read from files: the same image runs anywhere, configured from
// outside.
package config

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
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
	MaxUploadBytes int64  // uploads larger than this are refused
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
	}

	// Collect every missing setting, so one run reports them all.
	required := []struct{ name, value string }{
		{"DATABASE_URL", cfg.DatabaseURL},
		{"S3_ENDPOINT", cfg.S3Endpoint},
		{"S3_BUCKET", cfg.S3Bucket},
		{"S3_ACCESS_KEY", cfg.S3AccessKey},
		{"S3_SECRET_KEY", cfg.S3SecretKey},
		{"CUSTOMER_TOKEN", cfg.CustomerToken},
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

	megabytes, err := strconv.ParseInt(valueOr(getenv("MAX_UPLOAD_MB"), "5"), 10, 64)
	if err != nil || megabytes <= 0 {
		// fmt.Errorf builds an error like Printf builds a string.
		return Config{}, fmt.Errorf("MAX_UPLOAD_MB must be a whole number above 0, got %q", getenv("MAX_UPLOAD_MB"))
	}
	cfg.MaxUploadBytes = megabytes * 1024 * 1024

	return cfg, nil
}

func valueOr(value, fallback string) string {
	if value == "" {
		return fallback
	}
	return value
}
