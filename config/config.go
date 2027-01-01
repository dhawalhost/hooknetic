package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Addr          string
	DatabaseURL   string
	PublicURL     string
	AdminToken    string
	SecretKey     string
	Workers       int
	RetentionDays int
	// OpenSignup lets anyone create an account, for a hosted service.
	OpenSignup bool
	// FreeEvents is the monthly limit given to projects that users create. 0 means none.
	FreeEvents int64
	LicenseKey string
	// AllowPrivate permits http:// and private-network endpoints. Local development only.
	AllowPrivate bool
}

func Load() (Config, error) {
	c := Config{
		Addr:        env("HOOKENTO_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		PublicURL:   strings.TrimRight(env("HOOKENTO_PUBLIC_URL", "http://localhost:8080"), "/"),
		AdminToken:  os.Getenv("HOOKENTO_ADMIN_TOKEN"),
		SecretKey:   os.Getenv("HOOKENTO_SECRET_KEY"),
	}
	var err error
	if c.Workers, err = strconv.Atoi(env("HOOKENTO_WORKERS", "50")); err != nil || c.Workers < 1 {
		return c, errors.New("HOOKENTO_WORKERS must be a positive number")
	}
	if c.RetentionDays, err = strconv.Atoi(env("HOOKENTO_RETENTION_DAYS", "30")); err != nil || c.RetentionDays < 1 {
		return c, errors.New("HOOKENTO_RETENTION_DAYS must be a positive number")
	}
	if c.AllowPrivate, err = strconv.ParseBool(env("HOOKENTO_ALLOW_PRIVATE", "false")); err != nil {
		return c, errors.New("HOOKENTO_ALLOW_PRIVATE must be true or false")
	}
	if c.OpenSignup, err = strconv.ParseBool(env("HOOKENTO_OPEN_SIGNUP", "false")); err != nil {
		return c, errors.New("HOOKENTO_OPEN_SIGNUP must be true or false")
	}
	if c.FreeEvents, err = strconv.ParseInt(env("HOOKENTO_FREE_EVENTS", "0"), 10, 64); err != nil || c.FreeEvents < 0 {
		return c, errors.New("HOOKENTO_FREE_EVENTS must be 0 or more")
	}
	c.LicenseKey = os.Getenv("HOOKENTO_LICENSE")
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if len(c.SecretKey) < 32 || len(c.AdminToken) < 32 {
		return c, errors.New("HOOKENTO_SECRET_KEY and HOOKENTO_ADMIN_TOKEN must each be at least 32 characters")
	}
	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
