package main

import "testing"

func TestServiceName(t *testing.T) {
	if got := serviceName(); got != "lab" {
		t.Fatalf("serviceName() = %q, want %q", got, "lab")
	}
}
