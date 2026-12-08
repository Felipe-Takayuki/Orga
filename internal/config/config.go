// Package config carrega e valida a configuração via variáveis de ambiente.
package config

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // embute a base de fusos para imagens mínimas
)

// Config é a configuração completa da aplicação.
type Config struct {
	TelegramToken         string
	TelegramAllowedUserID int64

	OpenRouterAPIKey  string
	OpenRouterModels  []string
	OpenRouterBaseURL string

	DashboardPassword string
	SessionSecret     string
	CookieSecure      bool
	Domain            string

	Timezone string
	Location *time.Location

	DBPath    string
	BackupDir string

	ListenAddr string
	LogLevel   slog.Level
}

// Load lê as variáveis de ambiente e valida o essencial.
func Load() (*Config, error) {
	loadDotEnv()

	c := &Config{
		TelegramToken:         env("TELEGRAM_BOT_TOKEN", ""),
		TelegramAllowedUserID: envInt64("TELEGRAM_ALLOWED_USER_ID", 0),
		OpenRouterAPIKey:      env("OPENROUTER_API_KEY", ""),
		OpenRouterModels:      splitList(env("OPENROUTER_MODELS", "")),
		OpenRouterBaseURL:     strings.TrimRight(env("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1"), "/"),
		DashboardPassword:     env("DASHBOARD_PASSWORD", ""),
		SessionSecret:         env("SESSION_SECRET", ""),
		CookieSecure:          envBool("COOKIE_SECURE", true),
		Domain:                env("DOMAIN", ""),
		Timezone:              env("TZ", "America/Sao_Paulo"),
		DBPath:                env("DB_PATH", filepath.Join("data", "app.db")),
		ListenAddr:            env("LISTEN_ADDR", ":8080"),
	}

	loc, err := time.LoadLocation(c.Timezone)
	if err != nil {
		return nil, fmt.Errorf("TZ inválido (%q): %w", c.Timezone, err)
	}
	c.Location = loc

	c.BackupDir = env("BACKUP_DIR", filepath.Join(filepath.Dir(c.DBPath), "backups"))
	c.LogLevel = parseLevel(env("LOG_LEVEL", "info"))

	if c.DashboardPassword == "" {
		return nil, fmt.Errorf("DASHBOARD_PASSWORD é obrigatório (mínimo de 8 caracteres)")
	}
	if len(c.DashboardPassword) < 8 {
		return nil, fmt.Errorf("DASHBOARD_PASSWORD deve ter ao menos 8 caracteres")
	}

	// Segredo de sessão derivado da senha + caminho do banco quando não
	// informado: mantém os cookies válidos entre reinícios sem exigir
	// configuração extra.
	if c.SessionSecret == "" {
		sum := sha256.Sum256([]byte("orga|" + c.DashboardPassword + "|" + c.DBPath))
		c.SessionSecret = hex.EncodeToString(sum[:])
	}
	if len(c.SessionSecret) < 16 {
		return nil, fmt.Errorf("SESSION_SECRET deve ter ao menos 16 caracteres")
	}

	if c.TelegramAllowedUserID < 0 {
		return nil, fmt.Errorf("TELEGRAM_ALLOWED_USER_ID inválido")
	}

	return c, nil
}

// loadDotEnv carrega KEY=VALUE do arquivo .env no diretório atual, sem
// sobrescrever variáveis já presentes no ambiente. Arquivo ausente é ignorado.
func loadDotEnv() {
	raw, err := os.ReadFile(".env")
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && (val[0] == '"' || val[0] == '\'') && val[len(val)-1] == val[0] {
			val = val[1 : len(val)-1]
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		_ = os.Setenv(key, val)
	}
}

func env(key, def string) string {
	if v, ok := os.LookupEnv(key); ok {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt64(key string, def int64) int64 {
	raw := env(key, "")
	if raw == "" {
		return def
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return def
	}
	return v
}

func envBool(key string, def bool) bool {
	raw := strings.ToLower(env(key, ""))
	switch raw {
	case "1", "true", "yes", "on", "sim":
		return true
	case "0", "false", "no", "off", "nao", "não":
		return false
	}
	return def
}

func splitList(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
