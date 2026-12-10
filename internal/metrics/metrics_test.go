package metrics

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func almostEqual(a, b, eps float64) bool {
	return math.Abs(a-b) <= eps
}

func TestComputeDerivedAndCacheHitRate(t *testing.T) {
	pricer, err := NewPricer("")
	if err != nil {
		t.Fatalf("NewPricer failed: %v", err)
	}

	r := CallRecord{
		Model:           "Gemini 4 Neon (XHigh)",
		ModelSlug:       "gemini-4-neon",
		Result:          "OK",
		TTFT:            9*time.Second + 5738208*time.Nanosecond,
		StreamDuration:  6*time.Second + 363816667*time.Nanosecond,
		InputTokens:     2925,
		CacheReadTokens: 14756,
		OutputTokens:    918,
	}
	r.ComputeDerived(pricer)

	wantHit := float64(14756) / float64(2925+14756) * 100.0
	if !almostEqual(r.CacheHitRate, wantHit, 0.01) {
		t.Fatalf("CacheHitRate = %.4f, want %.4f", r.CacheHitRate, wantHit)
	}
	wantTPS := 918.0 / r.StreamDuration.Seconds()
	if !almostEqual(r.TokensPerSec, wantTPS, 0.05) {
		t.Fatalf("TokensPerSec = %.4f, want %.4f", r.TokensPerSec, wantTPS)
	}
	if !r.CostKnown {
		t.Fatal("expected gemini-4-neon cost to be known")
	}
	wantCost := (2925*2.50 + 14756*0.25 + 918*15.00) / 1_000_000.0
	if !almostEqual(r.CostUSD, wantCost, 1e-7) {
		t.Fatalf("CostUSD = %.8f, want %.8f", r.CostUSD, wantCost)
	}
}

func TestCustomPricingOverride(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "pricing.json")
	if err := os.WriteFile(cfgPath, []byte(`{
		"models": {
			"gemini-4-neon": {"input_per_m": 10.0, "cache_read_per_m": 1.0, "output_per_m": 40.0}
		}
	}`), 0o644); err != nil {
		t.Fatal(err)
	}

	p, err := NewPricer(cfgPath)
	if err != nil {
		t.Fatalf("NewPricer custom failed: %v", err)
	}
	if !p.UsingCustom() {
		t.Fatal("expected UsingCustom() == true")
	}

	cost, ok := p.Estimate("gemini-4-neon", "Gemini 4 Neon (XHigh)", 100_000, 500_000, 10_000)
	if !ok {
		t.Fatal("expected match")
	}
	// 0.1*10 + 0.5*1 + 0.01*40 = 1.0 + 0.5 + 0.4 = 1.9
	if !almostEqual(cost, 1.9, 1e-9) {
		t.Fatalf("cost = %v, want 1.9", cost)
	}
}

func TestAggregateAndGroupByModel(t *testing.T) {
	recs := []CallRecord{
		{Model: "ModelA", Result: "OK", InputTokens: 1000, CacheReadTokens: 3000, OutputTokens: 200, StreamDuration: 2 * time.Second, TTFT: 2 * time.Second, TotalLatency: 4 * time.Second, CostUSD: 0.01, CostKnown: true},
		{Model: "ModelA", Result: "OK", InputTokens: 2000, CacheReadTokens: 2000, OutputTokens: 400, StreamDuration: 2 * time.Second, TTFT: 4 * time.Second, TotalLatency: 6 * time.Second, CostUSD: 0.02, CostKnown: true},
		{Model: "ModelB", Result: "ERR", InputTokens: 500, CacheReadTokens: 0, OutputTokens: 0, TTFT: 1 * time.Second, TotalLatency: 1 * time.Second},
	}

	sum := Aggregate("all", recs)
	if sum.Count != 3 || sum.OKCount != 2 || sum.TimedCount != 2 {
		t.Fatalf("unexpected counts: %+v", sum)
	}
	// totalInput=3500, cache=5000 => 5000/8500 = 58.8235%
	if !almostEqual(sum.CacheHitRate, 5000.0/8500.0*100.0, 0.01) {
		t.Fatalf("CacheHitRate = %.4f", sum.CacheHitRate)
	}
	// weighted output=600 over 4s => 150 tok/s
	if !almostEqual(sum.AvgTokensPerSec, 150.0, 0.01) {
		t.Fatalf("AvgTokensPerSec = %.2f, want 150", sum.AvgTokensPerSec)
	}
	// nearest-rank P95 over [1s, 4s, 6s] => 6s
	if sum.P95Latency != 6*time.Second {
		t.Fatalf("P95Latency = %v, want 6s", sum.P95Latency)
	}

	groups := GroupByModel(recs)
	if len(groups) != 2 || groups[0].Label != "ModelA" || groups[0].Count != 2 {
		t.Fatalf("unexpected groups: %+v", groups)
	}
}

func TestBufferedSingleFrameFallback(t *testing.T) {
	r := CallRecord{
		Model:          "Claude Opus 5.5 (High)",
		Result:         "OK",
		TTFT:           9500 * time.Millisecond,
		StreamDuration: 62 * time.Millisecond,
		OutputTokens:   881,
	}
	r.ComputeDerived(nil)
	// Should fall back to TotalLatency (9.562s) => ~92.1 tok/s instead of 14,209 tok/s
	want := 881.0 / 9.562
	if !almostEqual(r.TokensPerSec, want, 0.2) {
		t.Fatalf("TokensPerSec = %.2f, want ~%.2f", r.TokensPerSec, want)
	}
}

func TestBaseModelKeyAndGrouping(t *testing.T) {
	cases := [][3]string{
		{"gemini-4-neon", "Gemini 4 Neon (XHigh)", "gemini-4-neon"},
		{"", "Gemini 4 Neon (XHigh)", "gemini-4-neon"},
		{"gemini-4-hydrogen-tiered-high", "Gemini 4 Hydrogen (High)", "gemini-4-hydrogen"},
		{"gemini-4-argon-trial", "Gemini 4 Argon (Medium)", "gemini-4-argon"},
		{"claude-opus-5-5-high", "Claude Opus 5.5 (High)", "claude-opus-5-5"},
		{"claude-opus-5-5-medium", "Claude Opus 5.5 (Medium)", "claude-opus-5-5"},
	}
	for _, c := range cases {
		if got := BaseModelKey(c[0], c[1]); got != c[2] {
			t.Errorf("BaseModelKey(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}

	recs := []CallRecord{
		{ModelSlug: "gemini-4-neon", Model: "Gemini 4 Neon (XHigh)", OutputTokens: 100, StreamDuration: time.Second},
		{ModelSlug: "", Model: "Gemini 4 Neon (High)", OutputTokens: 200, StreamDuration: time.Second},
		{ModelSlug: "gemini-4-hydrogen-tiered-high", Model: "Gemini 4 Hydrogen (High)", OutputTokens: 300, StreamDuration: time.Second},
	}
	groups := GroupByBaseModel(recs)
	if len(groups) != 2 || groups[0].Label != "gemini-4-neon" || groups[0].Count != 2 || groups[1].Label != "gemini-4-hydrogen" || groups[1].Count != 1 {
		t.Fatalf("unexpected base groups: %+v", groups)
	}
}
