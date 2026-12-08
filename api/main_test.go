package main

import "testing"

func TestServiceName(t *testing.T) {
	if got := serviceName(); got != "api" {
		t.Fatalf("serviceName() = %q, want %q", got, "api")
	}
}
