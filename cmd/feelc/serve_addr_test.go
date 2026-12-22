package main

import (
	"os"
	"strings"
	"testing"
)

func TestExposureWarning(t *testing.T) {
	for addr, exposed := range map[string]bool{
		defaultAddr: false, "localhost:8080": false, "127.0.0.2:80": false, "[::1]:8080": false,
		":8080": true, "0.0.0.0:8080": true, "[::]:8080": true, "192.168.1.20:8080": true, "rules.example:80": true,
	} {
		if got := exposureWarning(addr, false) != ""; got != exposed {
			t.Errorf("%s without a token: warning %v, want %v", addr, got, exposed)
		}
		if w := exposureWarning(addr, true); w != "" {
			t.Errorf("%s with a token: %q", addr, w)
		}
	}
}

// The image is the one place that must listen beyond the container, and it says so itself.
func TestDockerfileSetsItsAddress(t *testing.T) {
	b, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `CMD ["serve", "--project", "/work", "--addr", ":8080"`) {
		t.Error("the Docker CMD must set --addr :8080: the default only listens inside the container")
	}
}
