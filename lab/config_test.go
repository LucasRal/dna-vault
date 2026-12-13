package main

import (
	"strings"
	"testing"
	"time"
)

func env(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

func fullEnv() map[string]string {
	return map[string]string{
		"API_URL":           "http://api:8080",
		"LAB_TOKEN":         "lab-token",
		"OPERATOR_PASSWORD": "operator-secret",
	}
}

func TestLoadConfigAppliesDefaults(t *testing.T) {
	cfg, err := loadConfig(env(fullEnv()))
	if err != nil {
		t.Fatalf("loadConfig failed: %v", err)
	}
	if cfg.APIURL != "http://api:8080" || cfg.LabToken != "lab-token" || cfg.OperatorPassword != "operator-secret" {
		t.Errorf("unexpected config: %+v", cfg)
	}
	if cfg.CodecPath != "codec" {
		t.Errorf("CodecPath = %q, want codec (found on the PATH)", cfg.CodecPath)
	}
	if cfg.VaultDir != "/vault" || cfg.ListenAddr != ":8090" || cfg.PollInterval != 3*time.Second {
		t.Errorf("defaults: vault %q, listen %q, poll %v; want /vault, :8090, 3s", cfg.VaultDir, cfg.ListenAddr, cfg.PollInterval)
	}
}

func TestLoadConfigNamesEveryMissingSetting(t *testing.T) {
	_, err := loadConfig(env(map[string]string{}))
	if err == nil {
		t.Fatal("loadConfig succeeded with nothing set")
	}
	for _, name := range []string{"API_URL", "LAB_TOKEN", "OPERATOR_PASSWORD"} {
		if !strings.Contains(err.Error(), name) {
			t.Errorf("the error does not name %s: %v", name, err)
		}
	}
}

func TestThePrintSimulationIsOffUnlessADurationIsSet(t *testing.T) {
	cfg, err := loadConfig(env(fullEnv()))
	if err != nil || cfg.PrintDuration != 0 {
		t.Errorf("PrintDuration = %v, %v; want 0 by default (a write is immediate)", cfg.PrintDuration, err)
	}

	values := fullEnv()
	values["LAB_PRINT_DURATION"] = "6s"
	cfg, err = loadConfig(env(values))
	if err != nil || cfg.PrintDuration != 6*time.Second {
		t.Errorf("PrintDuration = %v, %v; want 6s", cfg.PrintDuration, err)
	}

	// Longer than a minute would run into the time limit of a decision.
	for _, bad := range []string{"-1s", "2m", "slow"} {
		values["LAB_PRINT_DURATION"] = bad
		if _, err := loadConfig(env(values)); err == nil || !strings.Contains(err.Error(), "LAB_PRINT_DURATION") {
			t.Errorf("LAB_PRINT_DURATION=%q: err = %v, want an error naming it", bad, err)
		}
	}
}

func TestLoadConfigRefusesBadValues(t *testing.T) {
	for name, value := range map[string]string{
		"LAB_POLL_INTERVAL": "soon",
		"API_URL":           "api:8080", // no http://
	} {
		values := fullEnv()
		values[name] = value
		if _, err := loadConfig(env(values)); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("%s=%q: err = %v, want an error naming it", name, value, err)
		}
	}
}
