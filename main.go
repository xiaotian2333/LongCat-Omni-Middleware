package main

import (
	"log"
	"net/http"
	"os"
	"strings"
)

func main() {
	cfg := Config{
		UpstreamBase:      getenv("UPSTREAM_BASE", "https://api.longcat.chat/openai"),
		AssistantHackMode: getenv("ASSISTANT_HACK_MODE", "assistant_to_user"),
		AssistantPrefix:   getenv("ASSISTANT_PREFIX", "[以下内容原本是 assistant 的历史回复]\n"),
		OutputModalities:  []string{"text"},
	}

	if v := strings.TrimSpace(os.Getenv("OUTPUT_MODALITIES")); v != "" {
		cfg.OutputModalities = splitCSV(v)
	}

	proxy, err := NewOmniProxy(cfg)
	if err != nil {
		log.Fatalf("init proxy failed: %v", err)
	}

	addr := getenv("LISTEN_ADDR", ":8080")
	log.Printf("omni middleware listening on %s", addr)
	log.Fatal(http.ListenAndServe(addr, proxy))
}

func getenv(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}
