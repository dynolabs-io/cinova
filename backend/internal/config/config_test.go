package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

// setEnv sets the required values and then the given ones. An empty value counts as not set.
func setEnv(t *testing.T, more map[string]string) {
	t.Helper()
	for k, v := range map[string]string{
		"DATABASE_URL": "postgres://db", "NEO4J_URI": "bolt://graph", "NEO4J_USER": "neo4j", "NEO4J_PASSWORD": "graph-secret",
		"REDIS_URL": "redis://cache:6379/1", "JWT_SECRET": "jwt-secret", "AXON_URL": "http://gateway",
	} {
		t.Setenv(k, v)
	}
	for k, v := range more {
		t.Setenv(k, v)
	}
}

func write(t *testing.T, dir, name, content string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadFromTheEnvironment(t *testing.T) {
	setEnv(t, map[string]string{"AXON_SEARCH_MODEL": "agent-fast"})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != "postgres://db" || c.RedisURL != "redis://cache:6379/1" || c.JWTSecret != "jwt-secret" {
		t.Errorf("got %+v", c)
	}
	if c.SearchModel != "agent-fast" || c.ChatModel == "" || c.EnrichmentModel == "" || c.TemporalNamespace != "default" {
		t.Errorf("models and namespace: %+v", c)
	}
}

func TestLoadSecretsFromFiles(t *testing.T) {
	dir := t.TempDir()
	setEnv(t, map[string]string{
		"JWT_SECRET": "", "JWT_SECRET_FILE": write(t, dir, "jwt", "from a file\n"),
		"REDIS_PASSWORD_FILE":  write(t, dir, "cache", "p@ss/w:rd\n"),
		"TMDB_API_KEY_FILE":    write(t, dir, "tmdb", "key"),
		"YOUTUBE_API_KEY_FILE": write(t, dir, "youtube", ""), // not filled in yet
	})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.JWTSecret != "from a file" || c.TMDBAPIKey != "key" {
		t.Errorf("got %q and %q", c.JWTSecret, c.TMDBAPIKey)
	}
	if want := "redis://:p%40ss%2Fw%3Ard@cache:6379/1"; c.RedisURL != want {
		t.Errorf("cache address %q, want %q", c.RedisURL, want)
	}
}

func TestLoadBuildsTheDatabaseAddress(t *testing.T) {
	dir := t.TempDir()
	for name, v := range map[string]string{
		"host": "db.example\n", "port": "5433", "database": "cinova", "username": "app user", "password": "p@ss/w:rd?#%", "sslmode": "require", "ca.crt": "",
	} {
		write(t, dir, name, v)
	}
	setEnv(t, map[string]string{"DATABASE_URL": "", "DATABASE_BINDING_DIR": dir})
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	pg, err := pgconn.ParseConfig(c.DatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if pg.Host != "db.example" || pg.Port != 5433 || pg.Database != "cinova" || pg.User != "app user" || pg.Password != "p@ss/w:rd?#%" || pg.TLSConfig == nil {
		t.Errorf("parsed as %s:%d/%s user %q password %q", pg.Host, pg.Port, pg.Database, pg.User, pg.Password)
	}
	write(t, dir, "ca.crt", "a certificate")
	if c, err = Load(); err != nil || !strings.Contains(c.DatabaseURL, "sslrootcert="+strings.ReplaceAll(filepath.Join(dir, "ca.crt"), "/", "%2F")) {
		t.Errorf("certificate not used: %v %s", err, c.DatabaseURL)
	}
}

func TestLoadNamesEverythingThatIsWrong(t *testing.T) {
	dir := t.TempDir()
	setEnv(t, map[string]string{
		"JWT_SECRET": "", "AXON_API_KEY_FILE": filepath.Join(dir, "missing"), "NEO4J_PASSWORD_FILE": write(t, dir, "empty", "\n"),
		"REDIS_URL": "redis://user:hidden@cache:port", "REDIS_PASSWORD": "hidden-too", "DATABASE_BINDING_DIR": dir,
	})
	_, err := Load()
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{"JWT_SECRET is not set", "AXON_API_KEY_FILE", "NEO4J_PASSWORD is not set", "REDIS_URL is not a valid address", filepath.Join(dir, "password")} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("%q is missing in: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "hidden") || strings.Count(err.Error(), "password") != 1 {
		t.Errorf("error shows a secret or names a problem twice: %v", err)
	}
}
