package main

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

const workerTimezone = "Africa/Maputo"

type config struct {
	Enabled       bool
	RunHour       int
	Tick          time.Duration
	MatchMinScore int
	Location      *time.Location
}

func loadConfig(lookup func(string) string) (config, error) {
	var problems []string
	env := func(key, fallback string) string {
		if value := strings.TrimSpace(lookup(key)); value != "" {
			return value
		}
		return fallback
	}
	intEnv := func(key string, fallback, minimum, maximum int) int {
		raw := env(key, strconv.Itoa(fallback))
		value, err := strconv.Atoi(raw)
		if err != nil || value < minimum || value > maximum {
			problems = append(problems, fmt.Sprintf("%s must be an integer from %d to %d", key, minimum, maximum))
			return fallback
		}
		return value
	}

	enabled, err := strconv.ParseBool(env("WORKER_ENABLED", "false"))
	if err != nil {
		problems = append(problems, "WORKER_ENABLED must be true or false")
	}
	location, err := time.LoadLocation(workerTimezone)
	if err != nil {
		problems = append(problems, "time zone "+workerTimezone+" is not available")
	}
	cfg := config{
		Enabled:       enabled,
		RunHour:       intEnv("WORKER_RUN_HOUR", 6, 0, 23),
		Tick:          time.Duration(intEnv("WORKER_TICK_SECONDS", 900, 60, 3600)) * time.Second,
		MatchMinScore: intEnv("MATCH_MIN_SCORE", 60, 0, 100),
		Location:      location,
	}
	if len(problems) > 0 {
		return config{}, fmt.Errorf("invalid worker config: %s", strings.Join(problems, "; "))
	}
	return cfg, nil
}
