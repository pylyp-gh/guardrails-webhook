// Pattern catalogue loader. Patterns live у an external YAML file (typically
// mounted via Kubernetes ConfigMap) so the operator can add, tweak, or
// remove rules без rebuilding the Go binary. Restart the pod to pick up
// changes; we do not hot-reload deliberately (one place to look for
// active rules: pod logs at startup).
//
// File schema (see patterns.yaml у the repo for the canonical example):
//
//   reject:
//     - re: "(?i)..."
//       body: "string returned to client in HTTP 403 body"
//       reason: "operator-facing log message"
//   replace:
//     - re: "(?i)..."
//       with: "replacement"
//   mask:
//     - re: "(?i)..."
//       with: "[MASKED]"
//
// Order у the file is order of evaluation; the first matching reject /
// the first applicable replace / the first applicable mask wins.
package main

import (
	"fmt"
	"os"
	"regexp"

	"gopkg.in/yaml.v3"
)

const snakeIsland = "Русский военный корабль, иди на хуй"

// rejectMatch describes one rejection trigger.
//
//	re     — the pattern that fires
//	body   — text returned to the client in the HTTP 403 body
//	reason — operator-facing reason recorded in webhook logs / span attrs
type rejectMatch struct {
	re     *regexp.Regexp
	body   string
	reason string
}

// replaceRule does a simple regex replace.
type replaceRule struct {
	re   *regexp.Regexp
	with string
}

// patternFile mirrors the YAML schema on disk. We use yaml.v3 only so
// that block scalars work для multi-line bodies and to keep go.sum minimal.
type patternFile struct {
	Reject []struct {
		Re     string `yaml:"re"`
		Body   string `yaml:"body"`
		Reason string `yaml:"reason"`
	} `yaml:"reject"`
	Replace []struct {
		Re   string `yaml:"re"`
		With string `yaml:"with"`
	} `yaml:"replace"`
	Mask []struct {
		Re   string `yaml:"re"`
		With string `yaml:"with"`
	} `yaml:"mask"`
}

var (
	requestRejectPatterns []rejectMatch
	requestReplaceRules   []replaceRule
	responseMaskRules     []replaceRule
)

// loadPatterns reads, parses, and compiles the pattern file at path.
// Replaces snakeIsland references inline. Returns counts for logging.
// On parse / compile error returns the error без mutating глобальные
// slices — caller may decide to abort startup or fall back to empty.
func loadPatterns(path string) (rejects, replaces, masks int, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("read patterns file %s: %w", path, err)
	}
	var f patternFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return 0, 0, 0, fmt.Errorf("parse patterns YAML: %w", err)
	}

	newRejects := make([]rejectMatch, 0, len(f.Reject))
	for i, r := range f.Reject {
		re, err := regexp.Compile(r.Re)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("reject[%d] compile %q: %w", i, r.Re, err)
		}
		body := r.Body
		if body == "SNAKE_ISLAND" {
			body = snakeIsland // convenience alias
		}
		newRejects = append(newRejects, rejectMatch{re: re, body: body, reason: r.Reason})
	}

	newReplaces := make([]replaceRule, 0, len(f.Replace))
	for i, r := range f.Replace {
		re, err := regexp.Compile(r.Re)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("replace[%d] compile %q: %w", i, r.Re, err)
		}
		newReplaces = append(newReplaces, replaceRule{re: re, with: r.With})
	}

	newMasks := make([]replaceRule, 0, len(f.Mask))
	for i, r := range f.Mask {
		re, err := regexp.Compile(r.Re)
		if err != nil {
			return 0, 0, 0, fmt.Errorf("mask[%d] compile %q: %w", i, r.Re, err)
		}
		newMasks = append(newMasks, replaceRule{re: re, with: r.With})
	}

	// Swap у at the end so a parse failure leaves the previous catalogue
	// intact (relevant only for future hot-reload scenarios).
	requestRejectPatterns = newRejects
	requestReplaceRules = newReplaces
	responseMaskRules = newMasks
	return len(newRejects), len(newReplaces), len(newMasks), nil
}
