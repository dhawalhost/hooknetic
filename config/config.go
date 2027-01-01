// Package config loads settings from the environment, and optionally a YAML file.
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"

	kitconfig "github.com/dhawalhost/gokit/config"
)

// Config is gokit's shared configuration plus Hookento's own settings.
type Config struct {
	kitconfig.Config
	PublicURL     string
	AdminToken    string
	SecretKey     string
	LicenseKey    string
	MetricsAddr   string // kept off the public address; empty turns metrics off
	Workers       int
	RetentionDays int
	// OpenSignup lets anyone create an account, for a hosted service.
	OpenSignup bool
	// FreeEvents is the monthly limit given to projects that users create. 0 means none.
	FreeEvents int
	// AllowPrivate permits http:// and private-network endpoints. Local development only.
	AllowPrivate bool
}

// Load reads APP_* variables, and the file named by APP_CONFIG_FILE for gokit's settings.
func Load() (*Config, error) {
	base, err := kitconfig.Load(os.Getenv("APP_CONFIG_FILE"))
	if err != nil {
		return nil, err
	}
	var bad []error
	number := func(key string, def, least int) int {
		n, err := strconv.Atoi(env(key, strconv.Itoa(def)))
		if err != nil || n < least {
			bad = append(bad, errors.New(key+" must be a number, "+strconv.Itoa(least)+" or more"))
		}
		return n
	}
	yes := func(key string) bool {
		b, err := strconv.ParseBool(env(key, "false"))
		if err != nil {
			bad = append(bad, errors.New(key+" must be true or false"))
		}
		return b
	}
	c := &Config{
		Config:        *base,
		PublicURL:     strings.TrimRight(env("APP_PUBLIC_URL", "http://localhost:8080"), "/"),
		AdminToken:    os.Getenv("APP_ADMIN_TOKEN"),
		SecretKey:     os.Getenv("APP_SECRET_KEY"),
		LicenseKey:    os.Getenv("APP_LICENSE"),
		MetricsAddr:   os.Getenv("APP_METRICS_ADDR"),
		Workers:       number("APP_WORKERS", 50, 1),
		RetentionDays: number("APP_RETENTION_DAYS", 30, 1),
		FreeEvents:    number("APP_FREE_EVENTS", 0, 0),
		OpenSignup:    yes("APP_OPEN_SIGNUP"),
		AllowPrivate:  yes("APP_ALLOW_PRIVATE"),
	}
	if c.Database.DSN == "" {
		bad = append(bad, errors.New("APP_DATABASE_DSN is required"))
	}
	if len(c.SecretKey) < 32 || len(c.AdminToken) < 32 {
		bad = append(bad, errors.New("APP_SECRET_KEY and APP_ADMIN_TOKEN must each be at least 32 characters"))
	}
	return c, errors.Join(bad...)
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
