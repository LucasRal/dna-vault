package config

import (
	"strings"
	"testing"
	"time"
)

// fullEnv is a complete, valid environment, as a map.
func fullEnv() map[string]string {
	return map[string]string{
		"DATABASE_URL":   "postgres://u:p@db:5432/app",
		"S3_ENDPOINT":    "http://objectstore:8333",
		"S3_BUCKET":      "packages",
		"S3_ACCESS_KEY":  "key",
		"S3_SECRET_KEY":  "secret",
		"CUSTOMER_TOKEN": "token",
		"LAB_TOKEN":      "lab-token",
	}
}

// lookup turns a map into the function Load reads settings with.
func lookup(env map[string]string) func(string) string {
	return func(name string) string { return env[name] }
}

func TestLoadReadsEverySettingAndAppliesDefaults(t *testing.T) {
	cfg, err := Load(lookup(fullEnv()))
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}

	if cfg.DatabaseURL != "postgres://u:p@db:5432/app" || cfg.S3Endpoint != "http://objectstore:8333" ||
		cfg.S3Bucket != "packages" || cfg.S3AccessKey != "key" || cfg.S3SecretKey != "secret" ||
		cfg.CustomerToken != "token" {
		t.Errorf("unexpected config: %+v", cfg)
	}
	if cfg.MaxUploadBytes != 5*1024*1024 {
		t.Errorf("MaxUploadBytes = %d, want 5 MB by default", cfg.MaxUploadBytes)
	}
	if cfg.ListenAddr != ":8080" || cfg.S3Region != "us-east-1" {
		t.Errorf("defaults: ListenAddr = %q, S3Region = %q", cfg.ListenAddr, cfg.S3Region)
	}
}

func TestLoadReadsTheUploadLimit(t *testing.T) {
	env := fullEnv()
	env["MAX_UPLOAD_MB"] = "20"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.MaxUploadBytes != 20*1024*1024 {
		t.Errorf("MaxUploadBytes = %d, want 20 MB", cfg.MaxUploadBytes)
	}
}

func TestLoadNamesEveryMissingSettingAtOnce(t *testing.T) {
	env := fullEnv()
	delete(env, "DATABASE_URL")
	delete(env, "S3_SECRET_KEY")

	_, err := Load(lookup(env))

	if err == nil {
		t.Fatal("Load succeeded with settings missing")
	}
	for _, name := range []string{"DATABASE_URL", "S3_SECRET_KEY"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}
	// A secret's value must never appear in an error message.
	if strings.Contains(err.Error(), "secret") && !strings.Contains(err.Error(), "S3_SECRET_KEY") {
		t.Errorf("the error may leak a value: %v", err)
	}
}

func TestLoadRefusesABadUploadLimit(t *testing.T) {
	for _, value := range []string{"abc", "0", "-3", "1.5"} {
		env := fullEnv()
		env["MAX_UPLOAD_MB"] = value

		if _, err := Load(lookup(env)); err == nil || !strings.Contains(err.Error(), "MAX_UPLOAD_MB") {
			t.Errorf("MAX_UPLOAD_MB=%q: err = %v, want an error naming MAX_UPLOAD_MB", value, err)
		}
	}
}

func workerEnv() map[string]string {
	env := fullEnv()
	delete(env, "CUSTOMER_TOKEN") // the worker serves no HTTP, so needs no token
	delete(env, "LAB_TOKEN")
	return env
}

func TestLoadWorkerAppliesDefaults(t *testing.T) {
	cfg, err := LoadWorker(lookup(workerEnv()))
	if err != nil {
		t.Fatalf("LoadWorker failed: %v", err)
	}

	if cfg.PollInterval != time.Second || cfg.StaleAfter != 5*time.Minute || cfg.CodecTimeout != 2*time.Minute {
		t.Errorf("defaults: poll %v, stale %v, codec timeout %v; want 1s, 5m, 2m", cfg.PollInterval, cfg.StaleAfter, cfg.CodecTimeout)
	}
	if cfg.RestoreTTL != time.Hour {
		t.Errorf("default RESTORE_TTL = %v, want 1h", cfg.RestoreTTL)
	}
	if cfg.FailedRetention != 24*time.Hour {
		t.Errorf("default FAILED_RETENTION = %v, want 24h", cfg.FailedRetention)
	}
	if cfg.MaxAttempts != 3 || cfg.CodecPath != "codec" || cfg.WorkerName == "" {
		t.Errorf("defaults: attempts %d, codec %q, name %q", cfg.MaxAttempts, cfg.CodecPath, cfg.WorkerName)
	}
	if cfg.DatabaseURL == "" || cfg.S3Bucket != "packages" {
		t.Errorf("shared settings were not read: %+v", cfg)
	}
}

func TestLoadWorkerReadsDurations(t *testing.T) {
	env := workerEnv()
	env["STALE_AFTER"] = "90s"
	env["POLL_INTERVAL"] = "250ms"
	env["RESTORE_TTL"] = "15m"

	cfg, err := LoadWorker(lookup(env))
	if err != nil {
		t.Fatalf("LoadWorker failed: %v", err)
	}
	if cfg.RestoreTTL != 15*time.Minute {
		t.Errorf("RESTORE_TTL = %v, want 15m", cfg.RestoreTTL)
	}
	if cfg.StaleAfter != 90*time.Second || cfg.PollInterval != 250*time.Millisecond {
		t.Errorf("stale %v, poll %v; want 1m30s, 250ms", cfg.StaleAfter, cfg.PollInterval)
	}
}

func TestLoadWorkerRefusesBadSettings(t *testing.T) {
	for _, tc := range []struct{ name, value string }{
		{"STALE_AFTER", "five minutes"},
		{"STALE_AFTER", "0s"},
		{"POLL_INTERVAL", "-1s"},
		{"CODEC_TIMEOUT", "10"}, // a number with no unit
	} {
		env := workerEnv()
		env[tc.name] = tc.value
		if _, err := LoadWorker(lookup(env)); err == nil || !strings.Contains(err.Error(), tc.name) {
			t.Errorf("%s=%q: err = %v, want an error naming %s", tc.name, tc.value, err, tc.name)
		}
	}

	env := workerEnv()
	delete(env, "S3_BUCKET")
	if _, err := LoadWorker(lookup(env)); err == nil || !strings.Contains(err.Error(), "S3_BUCKET") {
		t.Errorf("missing S3_BUCKET: err = %v", err)
	}
}

func TestLoadNeedsALabTokenOfItsOwn(t *testing.T) {
	cfg, err := Load(lookup(fullEnv()))
	if err != nil || cfg.LabToken != "lab-token" {
		t.Fatalf("LabToken = %q, err = %v; want lab-token", cfg.LabToken, err)
	}

	env := fullEnv()
	delete(env, "LAB_TOKEN")
	if _, err := Load(lookup(env)); err == nil || !strings.Contains(err.Error(), "LAB_TOKEN") {
		t.Errorf("missing LAB_TOKEN: err = %v, want an error naming it", err)
	}

	// One shared secret would give the customer the lab's door, and the lab
	// the customer's. The two must differ.
	env = fullEnv()
	env["LAB_TOKEN"] = env["CUSTOMER_TOKEN"]
	if _, err := Load(lookup(env)); err == nil || !strings.Contains(err.Error(), "LAB_TOKEN") {
		t.Errorf("LAB_TOKEN equal to CUSTOMER_TOKEN: err = %v, want a refusal", err)
	}
}

func TestNobodySignsInByDefault(t *testing.T) {
	cfg, err := Load(lookup(fullEnv()))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuthMode != "token" {
		t.Errorf("AuthMode = %q, want token by default", cfg.AuthMode)
	}
}

func TestSignInModeReadsWhereTheProviderIsAndWhoTheTokensAreFor(t *testing.T) {
	env := fullEnv()
	env["AUTH_MODE"] = "oidc"
	env["OIDC_ISSUER"] = "http://localhost:8081/"
	env["OIDC_INTERNAL_URL"] = "http://zitadel-proxy"
	env["ZITADEL_PROJECT_ID"] = "403932236300156931"

	cfg, err := Load(lookup(env))
	if err != nil {
		t.Fatal(err)
	}
	// The issuer is compared character for character with the token's "iss",
	// which has no slash at the end.
	if cfg.AuthMode != "oidc" || cfg.OIDCIssuer != "http://localhost:8081" ||
		cfg.OIDCInternalURL != "http://zitadel-proxy" || cfg.OIDCAudience != "403932236300156931" {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestSignInModeNamesWhatIsMissing(t *testing.T) {
	env := fullEnv()
	env["AUTH_MODE"] = "oidc"
	_, err := Load(lookup(env))
	if err == nil || !strings.Contains(err.Error(), "OIDC_ISSUER") || !strings.Contains(err.Error(), "ZITADEL_PROJECT_ID") {
		t.Errorf("error = %v, want it to name OIDC_ISSUER and ZITADEL_PROJECT_ID", err)
	}
}

func TestAnUnknownAuthModeIsRefused(t *testing.T) {
	env := fullEnv()
	env["AUTH_MODE"] = "oidc " + "typo"
	if _, err := Load(lookup(env)); err == nil || !strings.Contains(err.Error(), "AUTH_MODE") {
		t.Errorf("error = %v, want a refusal naming AUTH_MODE: a typo must not fall back to the shared token", err)
	}
}
