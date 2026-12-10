package metrics

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// CallRecord represents one model invocation decoded from Antigravity's local SQLite DB.
type CallRecord struct {
	Timestamp       time.Time     `json:"timestamp"`
	Source          string        `json:"source"`
	ConversationID  string        `json:"conversation_id"`
	GenIndex        int           `json:"gen_index"`
	Model           string        `json:"model"`
	ModelSlug       string        `json:"model_slug,omitempty"`
	ModelEnum       uint64        `json:"model_enum,omitempty"`
	Result          string        `json:"result"`
	ErrorMsg        string        `json:"error,omitempty"`
	TTFT            time.Duration `json:"ttft_ns"`
	StreamDuration  time.Duration `json:"stream_duration_ns"`
	TotalLatency    time.Duration `json:"total_latency_ns"`
	TokensPerSec    float64       `json:"tokens_per_sec"`
	InputTokens     int64         `json:"input_tokens"`
	CacheReadTokens int64         `json:"cache_read_tokens"`
	CacheHitRate    float64       `json:"cache_hit_rate_pct"`
	OutputTokens    int64         `json:"output_tokens"`
	ThinkingTokens  int64         `json:"thinking_tokens,omitempty"`
	TextTokens      int64         `json:"text_tokens,omitempty"`
	CostUSD         float64       `json:"cost_usd"`
	CostKnown       bool          `json:"cost_known"`
}

const (
	// Minimum streaming window & upper physical ceiling to detect single-frame buffered
	// responses where server-side thinking happened during TTFT and flushed in one burst.
	minStreamWindowForTPS = 100 * time.Millisecond
	maxRealisticStreamTPS = 2000.0
)

// effectiveGenDuration returns the denominator duration for output throughput calculation.
// For normal streaming responses this is StreamDuration; for single-frame buffered bursts
// (where StreamDuration is tiny and yields an artificial >2000 t/s spike) it falls back to TotalLatency.
func (r *CallRecord) effectiveGenDuration() time.Duration {
	if r.StreamDuration > 0 {
		if r.TotalLatency > r.StreamDuration {
			if r.StreamDuration < minStreamWindowForTPS {
				return r.TotalLatency
			}
			if r.OutputTokens > 0 && float64(r.OutputTokens)/r.StreamDuration.Seconds() > maxRealisticStreamTPS {
				return r.TotalLatency
			}
		}
		return r.StreamDuration
	}
	return r.TotalLatency
}

// ComputeDerived fills TotalLatency, TokensPerSec, CacheHitRate, and CostUSD on r.
func (r *CallRecord) ComputeDerived(pricer *Pricer) {
	if r.TotalLatency <= 0 {
		r.TotalLatency = r.TTFT + r.StreamDuration
	}

	if dur := r.effectiveGenDuration(); r.OutputTokens > 0 && dur > 0 {
		r.TokensPerSec = float64(r.OutputTokens) / dur.Seconds()
	} else {
		r.TokensPerSec = 0
	}

	totalInput := r.InputTokens + r.CacheReadTokens
	if totalInput > 0 {
		r.CacheHitRate = float64(r.CacheReadTokens) / float64(totalInput) * 100.0
	} else {
		r.CacheHitRate = 0
	}

	if pricer != nil {
		r.CostUSD, r.CostKnown = pricer.Estimate(r.ModelSlug, r.Model, r.InputTokens, r.CacheReadTokens, r.OutputTokens)
	}
}

// MapStepStatus maps Antigravity's steps.status enum to a concise display result.
func MapStepStatus(status int, hasStep bool, outputTokens int64, errMsg string) string {
	if errMsg != "" {
		return "ERR"
	}
	if !hasStep {
		if outputTokens > 0 {
			return "OK"
		}
		return "EMPTY"
	}
	switch status {
	case 3:
		return "OK"
	case 2:
		return "RUN"
	case 4:
		return "WAIT"
	case 6:
		return "CANCEL"
	case 7:
		return "ERR"
	default:
		if outputTokens > 0 {
			return fmt.Sprintf("S%d", status)
		}
		return "UNKNOWN"
	}
}

// Summary aggregates metrics over a slice of CallRecords.
type Summary struct {
	Label           string        `json:"label"`
	Count           int           `json:"count"`
	OKCount         int           `json:"ok_count"`
	TimedCount      int           `json:"timed_count"`
	TotalInput      int64         `json:"input_tokens"`
	TotalCacheRead  int64         `json:"cache_read_tokens"`
	CacheHitRate    float64       `json:"cache_hit_rate_pct"`
	TotalOutput     int64         `json:"output_tokens"`
	TotalCostUSD    float64       `json:"cost_usd"`
	AnyCostKnown    bool          `json:"any_cost_known"`
	AvgTokensPerSec float64       `json:"avg_tokens_per_sec"`
	AvgTTFT         time.Duration `json:"avg_ttft_ns"`
	AvgLatency      time.Duration `json:"avg_latency_ns"`
	P50Latency      time.Duration `json:"p50_latency_ns"`
	P95Latency      time.Duration `json:"p95_latency_ns"`
}

// TotalTokens returns input + cache_read + output tokens.
func (s Summary) TotalTokens() int64 {
	return s.TotalInput + s.TotalCacheRead + s.TotalOutput
}

// Aggregate computes summary statistics over records.
func Aggregate(label string, records []CallRecord) Summary {
	s := Summary{Label: label, Count: len(records)}
	if len(records) == 0 {
		return s
	}

	var (
		weightedOut int64
		weightedDur time.Duration
		sumTPS      float64
		tpsCount    int
		sumTTFT     time.Duration
		ttftCount   int
		sumLatency  time.Duration
		latencies   []time.Duration
	)

	for _, r := range records {
		if r.Result == "OK" {
			s.OKCount++
		}
		s.TotalInput += r.InputTokens
		s.TotalCacheRead += r.CacheReadTokens
		s.TotalOutput += r.OutputTokens
		if r.CostKnown {
			s.TotalCostUSD += r.CostUSD
			s.AnyCostKnown = true
		}
		if dur := r.effectiveGenDuration(); r.OutputTokens > 0 && dur > 0 {
			weightedOut += r.OutputTokens
			weightedDur += dur
			s.TimedCount++
		} else if r.TokensPerSec > 0 {
			sumTPS += r.TokensPerSec
			tpsCount++
			s.TimedCount++
		}
		if r.TTFT > 0 {
			sumTTFT += r.TTFT
			ttftCount++
		}
		if r.TotalLatency > 0 {
			sumLatency += r.TotalLatency
			latencies = append(latencies, r.TotalLatency)
		}
	}

	totalPrompt := s.TotalInput + s.TotalCacheRead
	if totalPrompt > 0 {
		s.CacheHitRate = float64(s.TotalCacheRead) / float64(totalPrompt) * 100.0
	}
	if weightedDur > 0 {
		s.AvgTokensPerSec = float64(weightedOut) / weightedDur.Seconds()
	} else if tpsCount > 0 {
		s.AvgTokensPerSec = sumTPS / float64(tpsCount)
	}
	if ttftCount > 0 {
		s.AvgTTFT = sumTTFT / time.Duration(ttftCount)
	}
	if len(latencies) > 0 {
		s.AvgLatency = sumLatency / time.Duration(len(latencies))
		sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
		s.P50Latency = percentile(latencies, 0.50)
		s.P95Latency = percentile(latencies, 0.95)
	}
	return s
}

func percentile(sorted []time.Duration, p float64) time.Duration {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	// Standard nearest-rank method: ceil(p * N) - 1.
	idx := int(math.Ceil(p*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

// GroupByModel returns per-model Summary rows sorted by invocation count descending.
func GroupByModel(records []CallRecord) []Summary {
	groups := make(map[string][]CallRecord)
	for _, r := range records {
		key := r.Model
		if key == "" {
			key = "unknown"
		}
		groups[key] = append(groups[key], r)
	}
	return aggregateGroups(groups)
}

// BaseModelKey derives a concise model family slug (e.g. "gemini-4-neon", "gemini-4-hydrogen", "claude-opus-5-5").
func BaseModelKey(slug, display string) string {
	s := strings.ToLower(strings.TrimSpace(slug))
	if s == "" {
		s = strings.ToLower(strings.TrimSpace(display))
		if idx := strings.Index(s, "("); idx > 0 {
			s = strings.TrimSpace(s[:idx])
		}
		s = strings.ReplaceAll(s, " ", "-")
		s = strings.ReplaceAll(s, ".", "-")
	}
	for _, suf := range []string{
		"-tiered-xhigh", "-tiered-high", "-tiered-medium", "-tiered-low",
		"-xhigh", "-high", "-medium", "-low", "-trial",
	} {
		if strings.HasSuffix(s, suf) && len(s) > len(suf) {
			s = strings.TrimSuffix(s, suf)
			break
		}
	}
	if s == "" {
		return "unknown"
	}
	return s
}

// GroupByBaseModel returns per-base-model Summary rows sorted by invocation count descending.
func GroupByBaseModel(records []CallRecord) []Summary {
	groups := make(map[string][]CallRecord)
	for _, r := range records {
		key := BaseModelKey(r.ModelSlug, r.Model)
		groups[key] = append(groups[key], r)
	}
	return aggregateGroups(groups)
}

func aggregateGroups(groups map[string][]CallRecord) []Summary {
	out := make([]Summary, 0, len(groups))
	for model, recs := range groups {
		out = append(out, Aggregate(model, recs))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Count != out[j].Count {
			return out[i].Count > out[j].Count
		}
		return out[i].Label < out[j].Label
	})
	return out
}
