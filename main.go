// guardrails-webhook is an agentgateway Guardrail Webhook API server
// tuned for the kagent-flux-lab demo. It exposes two endpoints,
// /request and /response, that agentgateway calls synchronously to vet
// LLM prompts and replies before forwarding them.
//
// Pattern catalogue lives у patterns.go. Summary of behaviour:
//
//   /request (pre-LLM):
//     * RejectAction (403) on prompt-injection attempts, secret-
//       exfiltration phrasing, positive-russia / russian-warship
//       triggers, and the putin-birthday meme question. The 403 body
//       carries either a generic block notice or the iconic Snake
//       Island response для russophile bait.
//     * MaskAction inline rewrites the russian dictator's name and
//       aliases to "хуйло" before the model sees the prompt so the
//       reply adopts our terminology naturally.
//     * PassAction otherwise.
//
//   /response (post-LLM):
//     * MaskAction on secret-shaped strings the LLM might have
//       hallucinated or reflected: JWTs, OpenAI-style keys, AWS access
//       keys, raw Bearer tokens, PEM blocks, "password = ..." literals.
//     * PassAction otherwise.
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

// ----- action builders ------------------------------------------------------

func passAction(reason string) map[string]any {
	return map[string]any{
		"type":   "pass",
		"reason": reason,
	}
}

func rejectAction(statusCode int, body, reason string) map[string]any {
	return map[string]any{
		"type":        "reject",
		"body":        body,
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

// ----- helpers --------------------------------------------------------------

// firstReject walks the rejection patterns over a single string and
// returns the first match, or (nil, false) якщо нічого не спрацювало.
// We bail on the first match so the operator sees the highest-priority
// reason у logs.
func firstReject(s string) (*rejectMatch, bool) {
	for i := range requestRejectPatterns {
		if requestRejectPatterns[i].re.MatchString(s) {
			return &requestRejectPatterns[i], true
		}
	}
	return nil, false
}

// applyReplaces runs every replaceRule on the string. Returns (new, true)
// якщо at least one rule fired (so handler emits MaskAction), or
// (original, false) otherwise (so handler emits PassAction).
func applyReplaces(s string, rules []replaceRule) (string, bool) {
	out := s
	changed := false
	for _, r := range rules {
		newOut := r.re.ReplaceAllString(out, r.with)
		if newOut != out {
			changed = true
			out = newOut
		}
	}
	return out, changed
}

// ----- handlers -------------------------------------------------------------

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

	// Pass 1: reject patterns. Scan every message; the first match
	// short-circuits з RejectAction.
	for _, m := range req.Body.Messages {
		if hit, ok := firstReject(m.Content); ok {
			log.Printf("/request REJECT [%s]: %s", m.Role, hit.reason)
			writeJSON(w, PromptResponse{
				Action: rejectAction(http.StatusForbidden, hit.body, hit.reason),
			})
			return
		}
	}

	// Pass 2: inline replacements. Build a (possibly) rewritten copy.
	// Эmit MaskAction only якщо щось реально змінилось — agentgateway
	// then forwards the rewritten body upstream to the LLM.
	rewrote := false
	out := make([]Message, len(req.Body.Messages))
	for i, m := range req.Body.Messages {
		newContent, changed := applyReplaces(m.Content, requestReplaceRules)
		out[i] = Message{Role: m.Role, Content: newContent}
		if changed {
			rewrote = true
		}
	}
	if rewrote {
		log.Printf("/request MASK: applied request rewrite rules")
		writeJSON(w, PromptResponse{
			Action: maskAction(PromptMessages{Messages: out},
				"applied request-side replacement rules"),
		})
		return
	}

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

	// Apply response-side mask rules across every choice. Reject is not
	// used on the response side тут: by the time the LLM has spoken, we
	// prefer to scrub the secret-shaped output rather than withhold it
	// entirely (the rest of the reply may still be useful).
	rewrote := false
	out := make([]Choice, len(req.Body.Choices))
	for i, c := range req.Body.Choices {
		newContent, changed := applyReplaces(c.Message.Content, responseMaskRules)
		out[i] = Choice{Message: Message{Role: c.Message.Role, Content: newContent}}
		if changed {
			rewrote = true
		}
	}
	if rewrote {
		log.Printf("/response MASK: applied response mask rules")
		writeJSON(w, ResponseResponse{
			Action: maskAction(ResponseChoices{Choices: out},
				"applied response-side mask rules"),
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
	patternsPath := flag.String("patterns", envOr("PATTERNS_PATH", "/app/patterns.yaml"), "path to patterns YAML file")
	flag.Parse()

	rejects, replaces, masks, err := loadPatterns(*patternsPath)
	if err != nil {
		log.Fatalf("load patterns: %v", err)
	}
	log.Printf("loaded patterns from %s: reject=%d replace=%d mask=%d",
		*patternsPath, rejects, replaces, masks)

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
