package main

import (
	"strings"
	"testing"
	"time"
)

func lookupFrom(values map[string]string) func(string) string {
	return func(key string) string { return values[key] }
}

func TestLoadConfigDefaults(t *testing.T) {
	cfg, err := loadConfig(lookupFrom(nil))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Enabled || cfg.RunHour != 6 || cfg.Tick != 15*time.Minute || cfg.MatchMinScore != 60 {
		t.Fatalf("defaults = %+v", cfg)
	}
	if cfg.Location.String() != "Africa/Maputo" {
		t.Fatalf("location = %s", cfg.Location)
	}
}

func TestLoadConfigRejectsInvalidValues(t *testing.T) {
	_, err := loadConfig(lookupFrom(map[string]string{
		"WORKER_ENABLED":      "maybe",
		"WORKER_RUN_HOUR":     "24",
		"WORKER_TICK_SECONDS": "5",
		"MATCH_MIN_SCORE":     "101",
	}))
	if err == nil {
		t.Fatal("invalid config accepted")
	}
	for _, key := range []string{"WORKER_ENABLED", "WORKER_RUN_HOUR", "WORKER_TICK_SECONDS", "MATCH_MIN_SCORE"} {
		if !strings.Contains(err.Error(), key) {
			t.Errorf("error does not mention %s: %v", key, err)
		}
	}
}
