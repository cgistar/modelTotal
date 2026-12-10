package metrics

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// PriceRate specifies estimated USD cost per 1 million tokens.
type PriceRate struct {
	InputPerM     float64 `json:"input_per_m"`
	CacheReadPerM float64 `json:"cache_read_per_m"`
	OutputPerM    float64 `json:"output_per_m"`
}

// PricingConfig is the JSON schema for ~/.config/modeltotal/pricing.json.
type PricingConfig struct {
	Note   string               `json:"note,omitempty"`
	Models map[string]PriceRate `json:"models"`
}

type priceRule struct {
	pattern string
	rate    PriceRate
}

// Pricer resolves estimated token costs by matching model slug or display name.
type Pricer struct {
	rules       []priceRule
	usingCustom bool
}

// DefaultPricing returns built-in estimated USD/1M-token rates for common Antigravity models.
func DefaultPricing() map[string]PriceRate {
	return map[string]PriceRate{
		"gemini-4-neon":         {InputPerM: 2.50, CacheReadPerM: 0.25, OutputPerM: 15.00},
		"gemini-4-carbon":       {InputPerM: 2.00, CacheReadPerM: 0.20, OutputPerM: 12.00},
		"gemini-4-argon":        {InputPerM: 1.25, CacheReadPerM: 0.125, OutputPerM: 10.00},
		"gemini-4-hydrogen":     {InputPerM: 0.50, CacheReadPerM: 0.05, OutputPerM: 3.00},
		"gemini-3-pro":          {InputPerM: 1.25, CacheReadPerM: 0.125, OutputPerM: 10.00},
		"gemini-3-flash":        {InputPerM: 0.30, CacheReadPerM: 0.03, OutputPerM: 2.50},
		"gemini-2.5-pro":        {InputPerM: 1.25, CacheReadPerM: 0.125, OutputPerM: 10.00},
		"gemini-2.5-flash-lite": {InputPerM: 0.10, CacheReadPerM: 0.01, OutputPerM: 0.40},
		"gemini-2.5-flash":      {InputPerM: 0.30, CacheReadPerM: 0.03, OutputPerM: 2.50},
		"claude-opus-5":         {InputPerM: 5.00, CacheReadPerM: 0.50, OutputPerM: 25.00},
		"claude-opus-4-6":       {InputPerM: 5.00, CacheReadPerM: 0.50, OutputPerM: 25.00},
		"claude-opus-4-5":       {InputPerM: 5.00, CacheReadPerM: 0.50, OutputPerM: 25.00},
		"claude-opus":           {InputPerM: 15.00, CacheReadPerM: 1.50, OutputPerM: 75.00},
		"claude-sonnet":         {InputPerM: 3.00, CacheReadPerM: 0.30, OutputPerM: 15.00},
		"claude-haiku":          {InputPerM: 1.00, CacheReadPerM: 0.10, OutputPerM: 5.00},
	}
}

// DefaultPricingPath returns ~/.config/modeltotal/pricing.json.
func DefaultPricingPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".config", "modeltotal", "pricing.json")
}

// NewPricer builds a Pricer merging default rates with an optional user JSON file.
func NewPricer(customPath string) (*Pricer, error) {
	merged := DefaultPricing()
	usingCustom := false

	loadPath := customPath
	explicit := customPath != ""
	if !explicit {
		loadPath = DefaultPricingPath()
	}

	if loadPath != "" {
		raw, err := os.ReadFile(loadPath)
		if err == nil {
			var cfg PricingConfig
			if err := json.Unmarshal(raw, &cfg); err != nil {
				return nil, err
			}
			for k, v := range cfg.Models {
				merged[strings.ToLower(strings.TrimSpace(k))] = v
			}
			usingCustom = true
		} else if explicit {
			return nil, err
		}
	}

	rules := make([]priceRule, 0, len(merged))
	for pat, rate := range merged {
		rules = append(rules, priceRule{pattern: strings.ToLower(pat), rate: rate})
	}
	// Longer patterns match first so e.g. "claude-opus-5" beats "claude-opus".
	sort.Slice(rules, func(i, j int) bool {
		if len(rules[i].pattern) != len(rules[j].pattern) {
			return len(rules[i].pattern) > len(rules[j].pattern)
		}
		return rules[i].pattern < rules[j].pattern
	})

	return &Pricer{rules: rules, usingCustom: usingCustom}, nil
}

// UsingCustom returns true when a user pricing.json override was loaded.
func (p *Pricer) UsingCustom() bool {
	return p != nil && p.usingCustom
}

// Estimate calculates the estimated USD cost for a single invocation.
func (p *Pricer) Estimate(slug, display string, inputTokens, cacheReadTokens, outputTokens int64) (float64, bool) {
	if p == nil {
		return 0, false
	}
	normSlug := normalizeModelKey(slug)
	normDisplay := normalizeModelKey(display)

	for _, rule := range p.rules {
		if (normSlug != "" && strings.Contains(normSlug, rule.pattern)) ||
			(normDisplay != "" && strings.Contains(normDisplay, rule.pattern)) {
			cost := (float64(inputTokens)*rule.rate.InputPerM +
				float64(cacheReadTokens)*rule.rate.CacheReadPerM +
				float64(outputTokens)*rule.rate.OutputPerM) / 1_000_000.0
			return cost, true
		}
	}
	return 0, false
}

func normalizeModelKey(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "-")
	s = strings.ReplaceAll(s, "_", "-")
	s = strings.ReplaceAll(s, ".", "-")
	return s
}

// WriteDefaultPricingFile writes an editable default pricing.json file.
func WriteDefaultPricingFile(path string) error {
	if path == "" {
		path = DefaultPricingPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	cfg := PricingConfig{
		Note:   "Estimated USD per 1M tokens. Longest substring match applies against model slug/display name.",
		Models: DefaultPricing(),
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o644)
}
