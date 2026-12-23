package config

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds all application configuration loaded from environment variables.
type Config struct {
	Port string

	DatabaseURL string

	Neo4jURI      string
	Neo4jUser     string
	Neo4jPassword string

	RedisURL string

	JWTSecret        string
	JWTAccessTTLSec  int
	JWTRefreshTTLSec int

	TMDBAPIKey string

	AxonURL    string
	AxonAPIKey string

	// AxonMaxCalls is how many model calls one process runs at once
	AxonMaxCalls int
	// Models, by the names that the gateway in AxonURL knows
	ChatModel       string
	SearchModel     string
	EnrichmentModel string

	LangfuseURL       string
	LangfusePublicKey string
	LangfuseSecretKey string

	LangflowURL    string
	LangflowFlowID string
	LangflowAPIKey string

	TemporalAddress   string
	TemporalNamespace string

	GroqAPIKey string // for Whisper STT via Groq (optional)

	YouTubeAPIKey string // for YouTube Data API v3 (video aspect ratio lookup)

	ExpoAccessToken string // for the Expo push service, only with enhanced push security (optional)

	LogLevel string
}

// Load reads the configuration from the environment. Every secret can also come from a
// file: DATABASE_URL_FILE names the file with the value of DATABASE_URL, and so on.
// Load fails if a required value is missing or a file cannot be read.
func Load() (*Config, error) {
	var e env
	c := &Config{
		Port:              Port(),
		DatabaseURL:       e.databaseURL(),
		Neo4jURI:          e.required("NEO4J_URI"),
		Neo4jUser:         e.required("NEO4J_USER"),
		Neo4jPassword:     e.required("NEO4J_PASSWORD"),
		RedisURL:          e.redisURL(),
		JWTSecret:         e.required("JWT_SECRET"),
		TMDBAPIKey:        e.get("TMDB_API_KEY"), // optional at startup; required only for ingestion
		AxonURL:           e.required("AXON_URL"),
		AxonAPIKey:        e.get("AXON_API_KEY"),
		AxonMaxCalls:      getEnvInt("AXON_MAX_CALLS", 4),
		ChatModel:         getEnv("AXON_CHAT_MODEL", "claude-haiku-4-5-20251001"),
		SearchModel:       getEnv("AXON_SEARCH_MODEL", "claude-sonnet-4-6"),
		EnrichmentModel:   getEnv("AXON_ENRICHMENT_MODEL", "claude-sonnet-4-6"),
		LangfuseURL:       getEnv("LANGFUSE_URL", ""),
		LangfusePublicKey: getEnv("LANGFUSE_PUBLIC_KEY", ""),
		LangfuseSecretKey: e.get("LANGFUSE_SECRET_KEY"),
		LangflowURL:       getEnv("LANGFLOW_URL", ""),
		LangflowFlowID:    getEnv("LANGFLOW_FLOW_ID", ""),
		LangflowAPIKey:    e.get("LANGFLOW_API_KEY"),
		TemporalAddress:   getEnv("TEMPORAL_ADDRESS", ""),
		TemporalNamespace: TemporalNamespace(),
		GroqAPIKey:        e.get("GROQ_API_KEY"),
		YouTubeAPIKey:     e.get("YOUTUBE_API_KEY"),
		ExpoAccessToken:   e.get("EXPO_ACCESS_TOKEN"),
		LogLevel:          getEnv("LOG_LEVEL", "info"),
		JWTAccessTTLSec:   getEnvInt("JWT_ACCESS_TTL_SEC", 900),      // 15 min
		JWTRefreshTTLSec:  getEnvInt("JWT_REFRESH_TTL_SEC", 2592000), // 30 days
	}
	if err := errors.Join(e.errs...); err != nil {
		return nil, err
	}
	return c, nil
}

// Port and TemporalNamespace are also for the ingestion worker, which runs without the
// rest of the configuration.
func Port() string {
	return getEnv("PORT", "8080")
}

// TemporalNamespace is the namespace for all workflows.
func TemporalNamespace() string {
	return getEnv("TEMPORAL_NAMESPACE", "default")
}

// env reads values and collects what is wrong with them. Its errors name variables and
// files, never a value.
type env struct{ errs []error }

// get returns the value of key, or the content of the file that key_FILE names. An empty
// file counts as not set: the platform creates one for a secret that nobody filled in yet.
func (e *env) get(key string) string {
	if path := os.Getenv(key + "_FILE"); path != "" {
		return e.file(key+"_FILE", path)
	}
	return os.Getenv(key)
}

func (e *env) required(key string) string {
	before := len(e.errs)
	v := e.get(key)
	if v == "" && len(e.errs) == before {
		e.errs = append(e.errs, fmt.Errorf("%s is not set", key))
	}
	return v
}

func (e *env) file(key, path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		e.errs = append(e.errs, fmt.Errorf("%s: %w", key, err))
	}
	return strings.TrimRight(string(b), "\r\n")
}

// databaseURL returns DATABASE_URL, or builds it from the folder DATABASE_BINDING_DIR.
// The platform writes a database login there as one file per value.
func (e *env) databaseURL() string {
	dir := os.Getenv("DATABASE_BINDING_DIR")
	if dir == "" {
		return e.required("DATABASE_URL")
	}
	read := func(name string) string {
		before, path := len(e.errs), filepath.Join(dir, name)
		v := e.file("DATABASE_BINDING_DIR", path)
		if v == "" && len(e.errs) == before {
			e.errs = append(e.errs, fmt.Errorf("DATABASE_BINDING_DIR: %s is empty", path))
		}
		return v
	}
	query := url.Values{"sslmode": {read("sslmode")}}
	if ca := filepath.Join(dir, "ca.crt"); fileExists(ca) {
		query.Set("sslrootcert", ca)
	}
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(read("username"), read("password")),
		Host:     net.JoinHostPort(read("host"), read("port")),
		Path:     "/" + read("database"),
		RawQuery: query.Encode(),
	}
	return u.String()
}

// redisURL returns REDIS_URL. The password can come separately, in REDIS_PASSWORD.
func (e *env) redisURL() string {
	raw, password := e.required("REDIS_URL"), e.get("REDIS_PASSWORD")
	if raw == "" || password == "" {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		e.errs = append(e.errs, errors.New("REDIS_URL is not a valid address")) // the parser's text would quote it
		return ""
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String()
}

func fileExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Size() > 0
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}
