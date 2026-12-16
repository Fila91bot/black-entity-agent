// Package config učitava konfiguraciju iz environment varijabli i <.dir>/.aicoder.json.
// API ključ se čita isključivo iz environmenta.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	ProviderOpenAI = "openai"
	ProviderMock   = "mock"

	DefaultBaseURL      = "https://api.openai.com/v1"
	DefaultModel        = "gpt-4o-mini"
	DefaultMaxTokens    = 2048
	DefaultTimeout      = 60 * time.Second
	DefaultMaxFileBytes = 256 * 1024

	// ConfigFileName je naziv neobavezne konfiguracijske datoteke u korijenu projekta.
	ConfigFileName = ".aicoder.json"
)

// Config je efektivna konfiguracija alata.
type Config struct {
	Provider     string
	BaseURL      string
	APIKey       string
	Model        string
	MaxTokens    int
	Timeout      time.Duration
	MaxFileBytes int64
	ExtraHeaders map[string]string
	Dir          string
}

type fileConfig struct {
	Provider       string            `json:"provider"`
	BaseURL        string            `json:"base_url"`
	Model          string            `json:"model"`
	MaxTokens      int               `json:"max_tokens"`
	TimeoutSeconds int               `json:"timeout_seconds"`
	MaxFileBytes   int64             `json:"max_file_bytes"`
	ExtraHeaders   map[string]string `json:"extra_headers"`
}

// Load čita <dir>/.aicoder.json (ako postoji) i nadjačava vrijednosti environment varijablama.
func Load(dir string) (Config, error) {
	cfg := Config{
		Provider:     ProviderOpenAI,
		BaseURL:      DefaultBaseURL,
		Model:        DefaultModel,
		MaxTokens:    DefaultMaxTokens,
		Timeout:      DefaultTimeout,
		MaxFileBytes: DefaultMaxFileBytes,
		ExtraHeaders: map[string]string{},
		Dir:          dir,
	}
	if dir != "" {
		data, err := os.ReadFile(filepath.Join(dir, ConfigFileName))
		switch {
		case err == nil:
			var fc fileConfig
			if err := json.Unmarshal(data, &fc); err != nil {
				return cfg, fmt.Errorf("neispravan %s: %w", ConfigFileName, err)
			}
			applyFile(&cfg, fc)
		case errors.Is(err, os.ErrNotExist):
		default:
			return cfg, fmt.Errorf("čitanje %s: %w", ConfigFileName, err)
		}
	}
	if err := applyEnv(&cfg); err != nil {
		return cfg, err
	}
	cfg.Provider = strings.ToLower(strings.TrimSpace(cfg.Provider))
	return cfg, nil
}

func applyFile(cfg *Config, fc fileConfig) {
	if fc.Provider != "" {
		cfg.Provider = fc.Provider
	}
	if fc.BaseURL != "" {
		cfg.BaseURL = fc.BaseURL
	}
	if fc.Model != "" {
		cfg.Model = fc.Model
	}
	if fc.MaxTokens > 0 {
		cfg.MaxTokens = fc.MaxTokens
	}
	if fc.TimeoutSeconds > 0 {
		cfg.Timeout = time.Duration(fc.TimeoutSeconds) * time.Second
	}
	if fc.MaxFileBytes > 0 {
		cfg.MaxFileBytes = fc.MaxFileBytes
	}
	for k, v := range fc.ExtraHeaders {
		cfg.ExtraHeaders[k] = v
	}
}

func applyEnv(cfg *Config) error {
	if v := strings.TrimSpace(os.Getenv("AICODER_PROVIDER")); v != "" {
		cfg.Provider = v
	}
	if v := firstEnv("AICODER_BASE_URL", "OPENAI_BASE_URL"); v != "" {
		cfg.BaseURL = v
	}
	if v := firstEnv("AICODER_API_KEY", "OPENAI_API_KEY"); v != "" {
		cfg.APIKey = v
	}
	if v := strings.TrimSpace(os.Getenv("AICODER_MODEL")); v != "" {
		cfg.Model = v
	}
	if v := strings.TrimSpace(os.Getenv("AICODER_MAX_TOKENS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("AICODER_MAX_TOKENS mora biti pozitivan cijeli broj, dobiveno %q", v)
		}
		cfg.MaxTokens = n
	}
	if v := strings.TrimSpace(os.Getenv("AICODER_TIMEOUT_SECONDS")); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return fmt.Errorf("AICODER_TIMEOUT_SECONDS mora biti pozitivan cijeli broj, dobiveno %q", v)
		}
		cfg.Timeout = time.Duration(n) * time.Second
	}
	if v := strings.TrimSpace(os.Getenv("AICODER_MAX_FILE_BYTES")); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("AICODER_MAX_FILE_BYTES mora biti pozitivan cijeli broj, dobiveno %q", v)
		}
		cfg.MaxFileBytes = n
	}
	return nil
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// Validate provjerava je li konfiguracija upotrebljiva za LLM pozive.
func (c Config) Validate() error {
	switch c.Provider {
	case ProviderOpenAI:
		if c.APIKey == "" {
			return errors.New("nedostaje API ključ: postavi AICODER_API_KEY (ili OPENAI_API_KEY) u environmentu")
		}
		if strings.TrimSpace(c.BaseURL) == "" {
			return errors.New("base URL nije postavljen (AICODER_BASE_URL)")
		}
		if strings.TrimSpace(c.Model) == "" {
			return errors.New("model nije postavljen (AICODER_MODEL)")
		}
	case ProviderMock:
		// mock provider ne treba ključ ni mrežu
	default:
		return fmt.Errorf("nepoznat provider %q (dozvoljeno: %s, %s)", c.Provider, ProviderOpenAI, ProviderMock)
	}
	return nil
}

// MaskedKey vraća maskirani API ključ siguran za ispis.
func (c Config) MaskedKey() string {
	if c.APIKey == "" {
		return "(nije postavljen)"
	}
	if len(c.APIKey) <= 8 {
		return "********"
	}
	return c.APIKey[:3] + "…" + c.APIKey[len(c.APIKey)-2:]
}

// Describe vraća višeredni opis efektivne konfiguracije s maskiranim ključem.
func (c Config) Describe() string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "provider: %s\n", c.Provider)
	fmt.Fprintf(&sb, "base_url: %s\n", c.BaseURL)
	fmt.Fprintf(&sb, "model: %s\n", c.Model)
	fmt.Fprintf(&sb, "api_key: %s\n", c.MaskedKey())
	fmt.Fprintf(&sb, "max_tokens: %d\n", c.MaxTokens)
	fmt.Fprintf(&sb, "timeout: %s\n", c.Timeout)
	fmt.Fprintf(&sb, "max_file_bytes: %d\n", c.MaxFileBytes)
	if len(c.ExtraHeaders) > 0 {
		keys := make([]string, 0, len(c.ExtraHeaders))
		for k := range c.ExtraHeaders {
			keys = append(keys, k)
		}
		sb.WriteString("extra_headers: ")
		sb.WriteString(strings.Join(keys, ", "))
		sb.WriteString("\n")
	}
	return sb.String()
}
