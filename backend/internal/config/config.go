package config

import (
	"encoding/base64"
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Env, Version, Commit, BuildTime, Bind, PublicURL, DatabaseDSN, RedisURL string
	SessionSecret                                                           string
	EncryptionKey                                                           []byte
	CookieSecure, AutoMigrate, AllowPrivateProbes, ICMPEnabled              bool
	InitialAdminEmail, InitialAdminPassword                                 string
	WorkerConcurrency                                                       int
	SchedulerInterval, SessionTTL                                           time.Duration
}

func Load() (Config, error) {
	c := Config{
		Env: env("APP_ENV", "production"), Version: env("APP_VERSION", "dev"),
		Commit: env("APP_COMMIT", "unknown"), BuildTime: env("APP_BUILD_TIME", "unknown"),
		Bind: env("APP_BIND", "0.0.0.0:8080"), PublicURL: strings.TrimRight(env("PUBLIC_URL", "http://localhost:8080"), "/"),
		DatabaseDSN: os.Getenv("DATABASE_DSN"), RedisURL: env("REDIS_URL", "redis://redis:6379/0"),
		SessionSecret: os.Getenv("SESSION_SECRET"), CookieSecure: boolEnv("COOKIE_SECURE", true),
		AutoMigrate: boolEnv("AUTO_MIGRATE", true), AllowPrivateProbes: boolEnv("ALLOW_PRIVATE_PROBE_TARGETS", false),
		ICMPEnabled: boolEnv("ICMP_ENABLED", false), InitialAdminEmail: os.Getenv("INITIAL_ADMIN_EMAIL"),
		InitialAdminPassword: os.Getenv("INITIAL_ADMIN_PASSWORD"), WorkerConcurrency: intEnv("WORKER_CONCURRENCY", 4),
		SchedulerInterval: durationEnv("SCHEDULER_TICK", 15*time.Second), SessionTTL: durationEnv("SESSION_TTL", 12*time.Hour),
	}
	if c.DatabaseDSN == "" {
		return c, errors.New("DATABASE_DSN is required")
	}
	if len(c.SessionSecret) < 32 {
		return c, errors.New("SESSION_SECRET must contain at least 32 characters")
	}
	key, err := base64.StdEncoding.DecodeString(os.Getenv("ENCRYPTION_KEY"))
	if err != nil || len(key) != 32 {
		return c, errors.New("ENCRYPTION_KEY must be base64 for exactly 32 bytes")
	}
	c.EncryptionKey = key
	return c, nil
}

func env(k, d string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return d
}
func boolEnv(k string, d bool) bool {
	v := os.Getenv(k)
	if v == "" {
		return d
	}
	b, e := strconv.ParseBool(v)
	if e != nil {
		return d
	}
	return b
}
func intEnv(k string, d int) int {
	v, e := strconv.Atoi(os.Getenv(k))
	if e != nil || v < 1 {
		return d
	}
	return v
}
func durationEnv(k string, d time.Duration) time.Duration {
	v, e := time.ParseDuration(os.Getenv(k))
	if e != nil {
		return d
	}
	return v
}
