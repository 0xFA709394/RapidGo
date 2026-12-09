package config

import (
	"strings"
	"testing"
	"time"
)

func TestHTTPDrainDelayValidation(t *testing.T) {
	cfg := Default()
	cfg.HTTP.DrainDelay = -time.Second
	if err := cfg.Validate(false); err == nil || !strings.Contains(err.Error(), "http.drain_delay") {
		t.Fatalf("Validate() error = %v", err)
	}
}
