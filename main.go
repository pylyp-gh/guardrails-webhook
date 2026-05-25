// guardrails-webhook is a minimal reference implementation of the
// agentgateway Guardrail Webhook API. It exposes two endpoints, /request
// and /response, that agentgateway calls synchronously to vet LLM
// prompts and replies before forwarding them.
//
// The behaviour mirrors the docs example so any reader who followed
// the agentgateway tutorial finds familiar semantics:
//   - if any prompt message contains the word "block", reject with 403
//   - if any prompt message contains the word "mask", return a masked
//     copy where "mask" is replaced with "****"
//   - otherwise pass the request through unchanged
//
// Wire formats follow the openapi spec at
// https://agentgateway.dev/docs/kubernetes/latest/llm/guardrails/webhook/openapi-spec/
// distilled to the minimum types Go has to marshal back.
package main

import (
	"encoding/json"
	"flag"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// ----- request side ---------------------------------------------------------

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type PromptMessages struct {
	Messages []Message `json:"messages"`
}

type PromptRequest struct {
	Body PromptMessages `json:"body"`
}

// PromptResponse is the wire envelope returned to agentgateway. Exactly
// one of the three action shapes is populated.
type PromptResponse struct {
	Action map[string]any `json:"action"`
}

// ----- response side --------------------------------------------------------

type Choice struct {
	Message Message `json:"message"`
}

type ResponseChoices struct {
	Choices []Choice `json:"choices"`
}

type ResponseRequest struct {
	Body ResponseChoices `json:"body"`
}

type ResponseResponse struct {
	Action map[string]any `json:"action"`
}

// ----- handlers -------------------------------------------------------------

// blockRe / maskRe are the trigger words this reference webhook reacts
// to. Lowercase compare so "BLOCK" / "Mask" also fire; this matches the
// hands-on feel of the docs example.
func contains(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), sub)
}

func passAction(reason string) map[string]any {
	return map[string]any{
		"type":   "pass",
		"reason": reason,
	}
}

func rejectAction(statusCode int, msg, reason string) map[string]any {
	return map[string]any{
		"type":        "reject",
		"body":        msg,
		"status_code": statusCode,
		"reason":      reason,
	}
}

func maskAction(body any, reason string) map[string]any {
	return map[string]any{
		"type":   "mask",
		"body":   body,
		"reason": reason,
	}
}

// maskWord replaces every occurrence of "mask" (case-insensitive) with
// four asterisks. Implemented as a manual loop so the casing of the
// original input is preserved everywhere else.
func maskWord(s string) string {
	low := strings.ToLower(s)
	idx := strings.Index(low, "mask")
	if idx < 0 {
		return s
	}
	var b strings.Builder
	prev := 0
	for idx >= 0 {
		b.WriteString(s[prev : prev+idx])
		b.WriteString("****")
		prev = prev + idx + 4
		low = low[idx+4:]
		idx = strings.Index(low, "mask")
	}
	b.WriteString(s[prev:])
	return b.String()
}

func handleRequest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req PromptRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("/request decode: %v", err)
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	// Pass 1: rejection trigger. The first message that contains the
	// trigger word short-circuits the rest.
	for _, m := range req.Body.Messages {
		if contains(m.Content, "block") {
			log.Printf("/request REJECT: %q in %s role", "block", m.Role)
			writeJSON(w, PromptResponse{
				Action: rejectAction(http.StatusForbidden,
					"blocked by guardrails: prompt contained forbidden term",
					"trigger word: block"),
			})
			return
		}
	}

	// Pass 2: mask trigger. Build a masked copy и return.
	needMask := false
	masked := make([]Message, len(req.Body.Messages))
	for i, m := range req.Body.Messages {
		if contains(m.Content, "mask") {
			needMask = true
			masked[i] = Message{Role: m.Role, Content: maskWord(m.Content)}
		} else {
			masked[i] = m
		}
	}
	if needMask {
		log.Printf("/request MASK: rewrote 'mask' to '****'")
		writeJSON(w, PromptResponse{
			Action: maskAction(PromptMessages{Messages: masked},
				"masked the literal word 'mask' to demonstrate MaskAction"),
		})
		return
	}

	// Default: PassAction.
	writeJSON(w, PromptResponse{Action: passAction("ok")})
}

func handleResponse(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req ResponseRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		log.Printf("/response decode: %v", err)
		http.Error(w, "bad json", http.StatusBadRequest)
		return
	}

	// LLM-side rejection is rare in real life but supported here for
	// symmetry with /request: a reply that contains "block" gets rejected
	// before being shown to the client.
	for _, c := range req.Body.Choices {
		if contains(c.Message.Content, "block") {
			log.Printf("/response REJECT: 'block' in assistant choice")
			writeJSON(w, ResponseResponse{
				Action: rejectAction(http.StatusForbidden,
					"blocked by guardrails: reply contained forbidden term",
					"trigger word: block"),
			})
			return
		}
	}

	// Mask rewrite mirrors the request path.
	needMask := false
	masked := make([]Choice, len(req.Body.Choices))
	for i, c := range req.Body.Choices {
		if contains(c.Message.Content, "mask") {
			needMask = true
			masked[i] = Choice{Message: Message{
				Role:    c.Message.Role,
				Content: maskWord(c.Message.Content),
			}}
		} else {
			masked[i] = c
		}
	}
	if needMask {
		log.Printf("/response MASK: rewrote 'mask' to '****'")
		writeJSON(w, ResponseResponse{
			Action: maskAction(ResponseChoices{Choices: masked},
				"masked the literal word 'mask' to demonstrate MaskAction"),
		})
		return
	}

	writeJSON(w, ResponseResponse{Action: passAction("ok")})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func main() {
	addr := flag.String("addr", envOr("ADDR", ":8000"), "listen address")
	flag.Parse()

	mux := http.NewServeMux()
	mux.HandleFunc("/request", handleRequest)
	mux.HandleFunc("/response", handleResponse)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})

	srv := &http.Server{
		Addr:              *addr,
		Handler:           logMiddleware(mux),
		ReadHeaderTimeout: 5 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	log.Printf("guardrails-webhook listening on %s", *addr)
	if err := srv.ListenAndServe(); err != nil {
		log.Fatalf("listen: %v", err)
	}
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func logMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		log.Printf("%s %s %s %v", r.RemoteAddr, r.Method, r.URL.Path, time.Since(start))
	})
}
