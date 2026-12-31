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
	// AllowPrivate permits http:// and private-network endpoints. Local development only.
	AllowPrivate bool
}

func Load() (Config, error) {
	c := Config{
		Addr:        env("HOOKNETIC_ADDR", ":8080"),
		DatabaseURL: os.Getenv("DATABASE_URL"),
		PublicURL:   strings.TrimRight(env("HOOKNETIC_PUBLIC_URL", "http://localhost:8080"), "/"),
		AdminToken:  os.Getenv("HOOKNETIC_ADMIN_TOKEN"),
		SecretKey:   os.Getenv("HOOKNETIC_SECRET_KEY"),
	}
	var err error
	if c.Workers, err = strconv.Atoi(env("HOOKNETIC_WORKERS", "50")); err != nil || c.Workers < 1 {
		return c, errors.New("HOOKNETIC_WORKERS must be a positive number")
	}
	if c.RetentionDays, err = strconv.Atoi(env("HOOKNETIC_RETENTION_DAYS", "30")); err != nil || c.RetentionDays < 1 {
		return c, errors.New("HOOKNETIC_RETENTION_DAYS must be a positive number")
	}
	if c.AllowPrivate, err = strconv.ParseBool(env("HOOKNETIC_ALLOW_PRIVATE", "false")); err != nil {
		return c, errors.New("HOOKNETIC_ALLOW_PRIVATE must be true or false")
	}
	if c.DatabaseURL == "" {
		return c, errors.New("DATABASE_URL is required")
	}
	if len(c.SecretKey) < 32 || len(c.AdminToken) < 32 {
		return c, errors.New("HOOKNETIC_SECRET_KEY and HOOKNETIC_ADMIN_TOKEN must each be at least 32 characters")
	}
	return c, nil
}

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
