package main

import (
	"flag"
	"fmt"
	"log"
	"net/http"
	"time"
)

// Build-time variables, injected by goreleaser / -ldflags "-X main.version=...".
var (
	version = "dev"
	commit  = "none"
	date    = "unknown"
)

func main() {
	showVersion := flag.Bool("version", false, "print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("openai-glm %s (commit: %s, built: %s)\n", version, commit, date)
		return
	}

	cfg, err := loadConfig()
	if err != nil {
		log.Fatalf("config error: %v", err)
	}

	p := NewProxy(cfg)

	mux := http.NewServeMux()
	mux.HandleFunc("/", p.handleRoot)
	mux.HandleFunc("/health", p.handleHealth)
	mux.HandleFunc("/v1/chat/completions", p.handleChatCompletions)
	mux.HandleFunc("/chat/completions", p.handleChatCompletions)
	mux.HandleFunc("/v1/responses", p.handleResponses)
	mux.HandleFunc("/v1/models", p.handleModels)
	mux.HandleFunc("/models", p.handleModels)

	srv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	log.Printf("openai-glm %s listening on http://localhost:%s", version, cfg.Port)
	log.Printf("  upstream : %s", cfg.ZAIBaseURL)
	if cfg.AltBaseURL != "" {
		log.Printf("  fallback : %s (auto-tried on 401/403/429)", cfg.AltBaseURL)
	}
	log.Printf("  model    : default=%s force=%q", cfg.DefaultModel, cfg.ForceModel)
	log.Printf("  clamp    : %v", cfg.ClampParams)
	switch {
	case cfg.ProxyAPIKey != "":
		log.Printf("  auth     : gated (clients send PROXY_API_KEY; upstream uses ZAI_API_KEY)")
	case cfg.ZAIAPIKey != "":
		log.Printf("  auth     : fixed ZAI_API_KEY (clients may omit a key)")
	default:
		log.Printf("  auth     : forward (clients send their z.ai key in Authorization)")
	}
	if cfg.Debug {
		log.Printf("  debug    : ON")
	}
	log.Printf("  OpenAI base_url for clients: http://localhost:%s/v1", cfg.Port)

	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("server error: %v", err)
	}
}
