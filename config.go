package main

import (
	"encoding/json"
	"os"
	"strings"
	"time"
)

// Config holds all proxy settings loaded from environment variables.

const (
	planStandard = "https://api.z.ai/api/paas/v4"
	planCoding   = "https://api.z.ai/api/coding/paas/v4"
)

type Config struct {
	ZAIAPIKey    string            // upstream z.ai API key (required)
	ZAIBaseURL   string            // upstream base, e.g. https://api.z.ai/api/paas/v4
	AltBaseURL   string            // alternate plan endpoint tried on 401 ("" disables fallback)
	Port         string            // local listen port
	DefaultModel string            // model used when client omits one
	ForceModel   string            // when set, every request uses this model
	ModelMap     map[string]string // alias -> real model (e.g. gpt-4o -> glm-5.2)
	ProxyAPIKey  string            // optional bearer token clients must present
	ClampParams  bool              // clamp temperature/top_p into z.ai ranges
	Debug        bool              // verbose logging
	HTTPTimeout  time.Duration     // upstream client timeout (0 = unlimited, for long streams)
}

func loadConfig() (*Config, error) {
	apiKey := os.Getenv("ZAI_API_KEY") // optional; when empty the proxy forwards the
	// client's Authorization header to z.ai (see Proxy.upstreamKeyFor).

	baseURL := strings.TrimRight(envOr("ZAI_BASE_URL", planStandard), "/")

	// Auto-pair the two z.ai plan endpoints so a 401 (wrong plan / Coding Plan
	// key on the standard endpoint, or vice-versa) triggers an automatic retry.
	// Only applies when using a built-in plan URL; a custom ZAI_BASE_URL is used as-is.
	alt := ""
	switch baseURL {
	case planStandard:
		alt = planCoding
	case planCoding:
		alt = planStandard
	}

	return &Config{
		ZAIAPIKey:    apiKey,
		ZAIBaseURL:   baseURL,
		AltBaseURL:   alt,
		Port:         envOr("PORT", "8787"),
		DefaultModel: envOr("DEFAULT_MODEL", "glm-5.2"),
		ForceModel:   os.Getenv("FORCE_MODEL"),
		ModelMap:     parseModelMap(os.Getenv("MODEL_MAP")),
		ProxyAPIKey:  os.Getenv("PROXY_API_KEY"),
		ClampParams:  envBoolOr("CLAMP_PARAMS", true),
		Debug:        envBoolOr("DEBUG", false),
		HTTPTimeout:  envDurationOr("HTTP_TIMEOUT", 0),
	}, nil
}

// resolveModel picks the upstream model for a given client-requested model.
func (c *Config) resolveModel(req string) string {
	if c.ForceModel != "" {
		return c.ForceModel
	}
	if req == "" || req == "auto" {
		return c.DefaultModel
	}
	if mapped, ok := c.ModelMap[req]; ok && mapped != "" {
		return mapped
	}
	return req
}

// --- env helpers ---

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envBoolOr(k string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(k))) {
	case "":
		return def
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func envDurationOr(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// parseModelMap accepts JSON `{"gpt-4o":"glm-5.2"}` or `gpt-4o=glm-5.2,gpt-4=glm-4.6`.
func parseModelMap(s string) map[string]string {
	out := map[string]string{}
	s = strings.TrimSpace(s)
	if s == "" {
		return out
	}
	if json.Unmarshal([]byte(s), &out) == nil {
		return out
	}
	for _, pair := range strings.Split(s, ",") {
		kv := strings.SplitN(pair, "=", 2)
		if len(kv) == 2 {
			out[strings.TrimSpace(kv[0])] = strings.TrimSpace(kv[1])
		}
	}
	return out
}
