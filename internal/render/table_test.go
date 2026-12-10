package render

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"modeltotal/internal/metrics"
)

func TestDisplayWidthCJKAndANSI(t *testing.T) {
	if got := DisplayWidth("时间"); got != 4 {
		t.Fatalf("DisplayWidth(时间) = %d, want 4", got)
	}
	if got := DisplayWidth("缓存命中率"); got != 10 {
		t.Fatalf("DisplayWidth(缓存命中率) = %d, want 10", got)
	}
	if got := DisplayWidth("\x1b[32m83.5%\x1b[0m"); got != 5 {
		t.Fatalf("DisplayWidth(ANSI) = %d, want 5", got)
	}
	if got := FormatInt(1475600); got != "1,475,600" {
		t.Fatalf("FormatInt = %q", got)
	}
}

func TestRenderCallsTableAlignment(t *testing.T) {
	ts := time.Date(2026, 11, 24, 15, 51, 12, 0, time.Local)
	recs := []metrics.CallRecord{
		{
			Timestamp:       ts,
			Model:           "Gemini 4 Neon (XHigh)",
			Result:          "OK",
			TokensPerSec:    144.3,
			TTFT:            9*time.Second + 5*time.Millisecond,
			TotalLatency:    15*time.Second + 370*time.Millisecond,
			InputTokens:     2925,
			CacheReadTokens: 14756,
			CacheHitRate:    83.5,
			OutputTokens:    918,
			CostUSD:         0.0248,
			CostKnown:       true,
		},
	}
	sum := metrics.Aggregate("合计", recs)

	var buf bytes.Buffer
	RenderCallsTable(&buf, recs, sum, Options{Color: false})
	out := buf.String()

	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 5 {
		t.Fatalf("expected 5 lines (header, rule, row, rule, footer), got %d:\n%s", len(lines), out)
	}
	wantWidth := DisplayWidth(lines[0])
	for i, line := range lines {
		if w := DisplayWidth(line); w != wantWidth {
			t.Errorf("line %d display width = %d, want %d\nline: %q", i, w, wantWidth, line)
		}
	}
	if !strings.Contains(out, "首字") || !strings.Contains(out, "9.0s") || !strings.Contains(out, "144.3t/s / 15.4s") {
		t.Fatalf("missing dedicated TTFT or speed/latency in output:\n%s", out)
	}

	var jbuf bytes.Buffer
	if err := RenderJSON(&jbuf, recs, sum, nil); err != nil {
		t.Fatalf("RenderJSON failed: %v", err)
	}
	var parsed map[string]any
	if err := json.Unmarshal(jbuf.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
}

func TestRenderCompactModelSummary(t *testing.T) {
	groups := []metrics.Summary{
		{
			Label:           "gemini-4-neon",
			Count:           76,
			TimedCount:      54,
			TotalInput:      2_300_000,
			TotalCacheRead:  7_410_000,
			TotalOutput:     90_000,
			AvgTokensPerSec: 148.2,
			AvgTTFT:         8800 * time.Millisecond,
			CacheHitRate:    76.32,
		},
	}
	var buf bytes.Buffer
	RenderCompactModelSummary(&buf, groups, 107, Options{Color: false})
	want := "gemini-4-neon: 76个请求·9.8Mtoken·148token/秒·54次计时·首字8.8秒·命中率76.32%·71%\n\n"
	if got := buf.String(); got != want {
		t.Fatalf("RenderCompactModelSummary:\ngot:  %q\nwant: %q", got, want)
	}
}
