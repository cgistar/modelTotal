package render

import (
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"modeltotal/internal/metrics"
)

// Options controls terminal / structured rendering.
type Options struct {
	Color         bool
	Verbose       bool
	ShowSource    bool
	UsingCustomPx bool
}

const (
	ansiReset  = "\x1b[0m"
	ansiBold   = "\x1b[1m"
	ansiDim    = "\x1b[2m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
)

func paint(enable bool, code, s string) string {
	if !enable || code == "" {
		return s
	}
	return code + s + ansiReset
}

// DisplayWidth calculates visual terminal column width of s, ignoring ANSI CSI sequences
// and treating East Asian wide / CJK characters as width 2.
func DisplayWidth(s string) int {
	w := 0
	inEsc := false
	for _, r := range s {
		if inEsc {
			if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
				inEsc = false
			}
			continue
		}
		if r == '\x1b' {
			inEsc = true
			continue
		}
		w += runeWidth(r)
	}
	return w
}

func runeWidth(r rune) int {
	if r == 0 || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if isWideRune(r) {
		return 2
	}
	return 1
}

func isWideRune(r rune) bool {
	return (r >= 0x1100 && r <= 0x115F) ||
		r == 0x2329 || r == 0x232A ||
		(r >= 0x2E80 && r <= 0x303E) ||
		(r >= 0x3040 && r <= 0x33FF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x4E00 && r <= 0xA4CF) ||
		(r >= 0xAC00 && r <= 0xD7A3) ||
		(r >= 0xF900 && r <= 0xFAFF) ||
		(r >= 0xFE10 && r <= 0xFE19) ||
		(r >= 0xFE30 && r <= 0xFE6F) ||
		(r >= 0xFF00 && r <= 0xFF60) ||
		(r >= 0xFFE0 && r <= 0xFFE6) ||
		(r >= 0x20000 && r <= 0x3FFFD)
}

func padCell(s string, width int, rightAlign bool) string {
	pad := width - DisplayWidth(s)
	if pad <= 0 {
		return s
	}
	spaces := strings.Repeat(" ", pad)
	if rightAlign {
		return spaces + s
	}
	return s + spaces
}

// FormatInt formats an integer with comma thousand separators (e.g. 14,755).
func FormatInt(n int64) string {
	neg := n < 0
	if neg {
		n = -n
	}
	s := strconv.FormatInt(n, 10)
	if len(s) <= 3 {
		if neg {
			return "-" + s
		}
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		if len(s) > rem {
			b.WriteByte(',')
		}
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// FormatDuration formats a latency duration concisely (e.g. 420ms, 5.3s, 15.1s).
func FormatDuration(d time.Duration) string {
	if d <= 0 {
		return "-"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// FormatSpeedLatency renders "119.7t/s / 15.1s" (streaming speed / total latency).
func FormatSpeedLatency(tps float64, total time.Duration) string {
	speedStr := "-"
	if tps > 0 {
		speedStr = fmt.Sprintf("%.1ft/s", tps)
	}
	if total <= 0 {
		return speedStr
	}
	return fmt.Sprintf("%s / %s", speedStr, FormatDuration(total))
}

// FormatCost renders estimated USD cost or "-" when unknown.
func FormatCost(cost float64, known bool) string {
	if !known {
		return "-"
	}
	if cost < 0.01 {
		return fmt.Sprintf("$%.4f", cost)
	}
	if cost < 1.0 {
		return fmt.Sprintf("$%.4f", cost)
	}
	return fmt.Sprintf("$%.3f", cost)
}

type tableDef struct {
	headers []string
	right   []bool
	rows    [][]string
	footer  []string
}

func renderGrid(w io.Writer, t tableDef, color bool) {
	cols := len(t.headers)
	widths := make([]int, cols)
	for i, h := range t.headers {
		widths[i] = DisplayWidth(h)
	}
	for _, row := range t.rows {
		for i := 0; i < cols && i < len(row); i++ {
			if dw := DisplayWidth(row[i]); dw > widths[i] {
				widths[i] = dw
			}
		}
	}
	for i := 0; i < cols && i < len(t.footer); i++ {
		if dw := DisplayWidth(t.footer[i]); dw > widths[i] {
			widths[i] = dw
		}
	}

	writeLine := func(cells []string, isHeader bool) {
		for i := 0; i < cols; i++ {
			if i > 0 {
				io.WriteString(w, "  ")
			}
			cell := ""
			if i < len(cells) {
				cell = cells[i]
			}
			out := padCell(cell, widths[i], t.right[i])
			if isHeader {
				out = paint(color, ansiBold, out)
			}
			io.WriteString(w, out)
		}
		io.WriteString(w, "\n")
	}

	writeRule := func() {
		for i := 0; i < cols; i++ {
			if i > 0 {
				io.WriteString(w, "  ")
			}
			io.WriteString(w, paint(color, ansiDim, strings.Repeat("─", widths[i])))
		}
		io.WriteString(w, "\n")
	}

	writeLine(t.headers, true)
	writeRule()
	for _, row := range t.rows {
		writeLine(row, false)
	}
	if len(t.footer) > 0 {
		writeRule()
		writeLine(t.footer, false)
	}
}

// FormatTokensCompact formats large token counts concisely (e.g. 9.8M, 12.3K, 1.2B).
func FormatTokensCompact(n int64) string {
	switch {
	case n >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(n)/1e9)
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 1_000:
		return fmt.Sprintf("%.1fK", float64(n)/1e3)
	default:
		return strconv.FormatInt(n, 10)
	}
}

// RenderCompactModelSummary renders one concise summary line per model above the main table:
// gemini-4-neon: 76个请求·9.8Mtoken·148token/秒·54次计时·首字8.8秒·命中率76.32%·71%
func RenderCompactModelSummary(w io.Writer, groups []metrics.Summary, totalRequests int, opts Options) {
	if len(groups) == 0 {
		return
	}
	for _, g := range groups {
		speedStr := "-token/秒"
		if g.AvgTokensPerSec > 0 {
			speedStr = fmt.Sprintf("%.0ftoken/秒", math.Round(g.AvgTokensPerSec))
		}
		ttftStr := "首字-"
		if g.AvgTTFT > 0 {
			ttftStr = fmt.Sprintf("首字%.1f秒", g.AvgTTFT.Seconds())
		}
		sharePct := 0.0
		if totalRequests > 0 {
			sharePct = float64(g.Count) / float64(totalRequests) * 100.0
		}
		modelLabel := paint(opts.Color, ansiCyan, g.Label)
		fmt.Fprintf(w, "%s: %d个请求·%stoken·%s·%d次计时·%s·命中率%.2f%%·%.0f%%\n",
			modelLabel,
			g.Count,
			FormatTokensCompact(g.TotalTokens()),
			speedStr,
			g.TimedCount,
			ttftStr,
			g.CacheHitRate,
			math.Round(sharePct),
		)
	}
	fmt.Fprintln(w)
}

// RenderCallsTable renders the primary 10-column invocation table (with dedicated TTFT column) + footer summary.
func RenderCallsTable(w io.Writer, records []metrics.CallRecord, summary metrics.Summary, opts Options) {
	if len(records) == 0 {
		fmt.Fprintln(w, "未找到符合条件的 Antigravity 模型调用记录。")
		return
	}

	headers := []string{"时间", "模型", "结果", "首字", "速度/延迟", "输入", "缓存读取", "缓存命中率", "输出", "费用"}
	right := []bool{false, false, false, true, false, true, true, true, true, true}

	rows := make([][]string, 0, len(records))
	for _, r := range records {
		timeStr := r.Timestamp.Format("01-02 15:04:05")
		modelStr := r.Model
		if opts.ShowSource && r.Source != "" {
			modelStr = fmt.Sprintf("[%s] %s", r.Source, modelStr)
		}

		resStr := r.Result
		switch r.Result {
		case "OK":
			resStr = paint(opts.Color, ansiGreen, r.Result)
		case "ERR":
			resStr = paint(opts.Color, ansiRed, r.Result)
		case "CANCEL", "RUN", "WAIT":
			resStr = paint(opts.Color, ansiYellow, r.Result)
		}

		ttftStr := FormatDuration(r.TTFT)
		speedLat := FormatSpeedLatency(r.TokensPerSec, r.TotalLatency)

		hitStr := fmt.Sprintf("%.1f%%", r.CacheHitRate)
		switch {
		case r.CacheHitRate >= 70:
			hitStr = paint(opts.Color, ansiGreen, hitStr)
		case r.CacheHitRate >= 30:
			hitStr = paint(opts.Color, ansiYellow, hitStr)
		default:
			hitStr = paint(opts.Color, ansiDim, hitStr)
		}

		outStr := FormatInt(r.OutputTokens)
		if opts.Verbose && (r.ThinkingTokens > 0 || r.TextTokens > 0) {
			outStr = fmt.Sprintf("%s (%s+%s)", outStr, FormatInt(r.ThinkingTokens), FormatInt(r.TextTokens))
		}

		rows = append(rows, []string{
			timeStr,
			paint(opts.Color, ansiCyan, modelStr),
			resStr,
			ttftStr,
			speedLat,
			FormatInt(r.InputTokens),
			FormatInt(r.CacheReadTokens),
			hitStr,
			outStr,
			FormatCost(r.CostUSD, r.CostKnown),
		})
	}

	footer := []string{
		paint(opts.Color, ansiBold, fmt.Sprintf("合计 (%d条)", summary.Count)),
		paint(opts.Color, ansiDim, fmt.Sprintf("P50 %s / P95 %s", FormatDuration(summary.P50Latency), FormatDuration(summary.P95Latency))),
		fmt.Sprintf("%d/%d", summary.OKCount, summary.Count),
		FormatDuration(summary.AvgTTFT),
		FormatSpeedLatency(summary.AvgTokensPerSec, summary.AvgLatency),
		paint(opts.Color, ansiBold, FormatInt(summary.TotalInput)),
		paint(opts.Color, ansiBold, FormatInt(summary.TotalCacheRead)),
		paint(opts.Color, ansiBold, fmt.Sprintf("%.1f%%", summary.CacheHitRate)),
		paint(opts.Color, ansiBold, FormatInt(summary.TotalOutput)),
		paint(opts.Color, ansiBold, FormatCost(summary.TotalCostUSD, summary.AnyCostKnown)),
	}

	renderGrid(w, tableDef{headers: headers, right: right, rows: rows, footer: footer}, opts.Color)
}

// RenderByModelTable renders a per-model aggregate breakdown table.
func RenderByModelTable(w io.Writer, groups []metrics.Summary, total metrics.Summary, opts Options) {
	if len(groups) == 0 {
		return
	}
	fmt.Fprintln(w)
	headers := []string{"模型", "次数(OK)", "首字", "速度/延迟", "P50/P95延迟", "输入", "缓存读取", "缓存命中率", "输出", "费用"}
	right := []bool{false, true, true, false, false, true, true, true, true, true}

	rows := make([][]string, 0, len(groups))
	for _, g := range groups {
		rows = append(rows, []string{
			paint(opts.Color, ansiCyan, g.Label),
			fmt.Sprintf("%d (%d)", g.Count, g.OKCount),
			FormatDuration(g.AvgTTFT),
			FormatSpeedLatency(g.AvgTokensPerSec, g.AvgLatency),
			fmt.Sprintf("%s/%s", FormatDuration(g.P50Latency), FormatDuration(g.P95Latency)),
			FormatInt(g.TotalInput),
			FormatInt(g.TotalCacheRead),
			fmt.Sprintf("%.1f%%", g.CacheHitRate),
			FormatInt(g.TotalOutput),
			FormatCost(g.TotalCostUSD, g.AnyCostKnown),
		})
	}

	footer := []string{
		paint(opts.Color, ansiBold, fmt.Sprintf("总计 (%d模型)", len(groups))),
		paint(opts.Color, ansiBold, fmt.Sprintf("%d (%d)", total.Count, total.OKCount)),
		FormatDuration(total.AvgTTFT),
		FormatSpeedLatency(total.AvgTokensPerSec, total.AvgLatency),
		fmt.Sprintf("%s/%s", FormatDuration(total.P50Latency), FormatDuration(total.P95Latency)),
		paint(opts.Color, ansiBold, FormatInt(total.TotalInput)),
		paint(opts.Color, ansiBold, FormatInt(total.TotalCacheRead)),
		paint(opts.Color, ansiBold, fmt.Sprintf("%.1f%%", total.CacheHitRate)),
		paint(opts.Color, ansiBold, FormatInt(total.TotalOutput)),
		paint(opts.Color, ansiBold, FormatCost(total.TotalCostUSD, total.AnyCostKnown)),
	}

	renderGrid(w, tableDef{headers: headers, right: right, rows: rows, footer: footer}, opts.Color)
}

// RenderJSON outputs records and summary as formatted JSON.
func RenderJSON(w io.Writer, records []metrics.CallRecord, summary metrics.Summary, groups []metrics.Summary) error {
	payload := struct {
		Records []metrics.CallRecord `json:"records"`
		Summary metrics.Summary      `json:"summary"`
		ByModel []metrics.Summary    `json:"by_model,omitempty"`
	}{
		Records: records,
		Summary: summary,
		ByModel: groups,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(payload)
}

// RenderCSV outputs records as RFC 4180 CSV.
func RenderCSV(w io.Writer, records []metrics.CallRecord) error {
	cw := csv.NewWriter(w)
	header := []string{"时间", "来源", "模型", "结果", "速度(tok/s)", "TTFT(s)", "总延迟(s)", "输入", "缓存读取", "缓存命中率(%)", "输出", "费用(USD)"}
	if err := cw.Write(header); err != nil {
		return err
	}
	for _, r := range records {
		costStr := ""
		if r.CostKnown {
			costStr = fmt.Sprintf("%.6f", r.CostUSD)
		}
		row := []string{
			r.Timestamp.Format(time.RFC3339),
			r.Source,
			r.Model,
			r.Result,
			fmt.Sprintf("%.2f", r.TokensPerSec),
			fmt.Sprintf("%.3f", r.TTFT.Seconds()),
			fmt.Sprintf("%.3f", r.TotalLatency.Seconds()),
			strconv.FormatInt(r.InputTokens, 10),
			strconv.FormatInt(r.CacheReadTokens, 10),
			fmt.Sprintf("%.2f", r.CacheHitRate),
			strconv.FormatInt(r.OutputTokens, 10),
			costStr,
		}
		if err := cw.Write(row); err != nil {
			return err
		}
	}
	cw.Flush()
	return cw.Error()
}
