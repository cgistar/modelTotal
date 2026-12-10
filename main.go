package main

import (
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"modeltotal/internal/metrics"
	"modeltotal/internal/render"
	"modeltotal/internal/source"
)

func main() {
	var (
		limit       = flag.Int("n", 10, "显示最近 N 条调用记录 (0 表示全部)")
		sourceMode  = flag.String("source", "all", "数据源: all (antigravity+cli+ide), app, cli, ide")
		customDir   = flag.String("dir", "", "指定自定义 .db 文件或目录路径")
		modelFilter = flag.String("model", "", "按模型名子串过滤 (忽略大小写)")
		sinceStr    = flag.String("since", "", "按时间过滤: today, 24h, 7d, 30m, all, 或 YYYY-MM-DD (默认顶部模型统计仅统计当天)")
		byModel     = flag.Bool("by-model", false, "附加按模型(含思考挡位)分组的详细汇总表")
		noSummary   = flag.Bool("no-summary", false, "隐藏顶部各模型精简统计，仅读取最近 N 条")
		format      = flag.String("format", "table", "输出格式: table, json, csv")
		watchDur    = flag.Duration("watch", 0, "定时刷新间隔 (例如 2s)")
		pricingPath = flag.String("pricing", "", "自定义定价 JSON 路径 (默认 ~/.config/modeltotal/pricing.json)")
		initPricing = flag.Bool("init-pricing", false, "生成默认 ~/.config/modeltotal/pricing.json 配置文件并退出")
		desc        = flag.Bool("desc", false, "按时间倒序显示 (最新在顶部)")
		noColor     = flag.Bool("no-color", false, "关闭终端 ANSI 配色")
		showSource  = flag.Bool("show-source", false, "在模型列前标注来源 [app]/[cli]/[ide]")
		verbose     = flag.Bool("verbose", false, "显示思考/正文输出 Token 拆分及扫描耗时详情")
	)
	flag.Parse()

	if *initPricing {
		target := *pricingPath
		if target == "" {
			target = metrics.DefaultPricingPath()
		}
		if err := metrics.WriteDefaultPricingFile(target); err != nil {
			fmt.Fprintf(os.Stderr, "生成定价配置失败: %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("已生成默认定价配置文件: %s\n", target)
		return
	}

	since, explicitAll, err := parseSince(*sinceStr)
	if err != nil {
		fmt.Fprintf(os.Stderr, "无效的 --since 参数: %v\n", err)
		os.Exit(1)
	}
	hasExplicitSince := strings.TrimSpace(*sinceStr) != ""

	pricer, err := metrics.NewPricer(*pricingPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "加载定价配置失败: %v\n", err)
		os.Exit(1)
	}

	useColor := !*noColor && isTerminal(os.Stdout)

	runOnce := func() error {
		showCompact := !*noSummary && strings.ToLower(*format) != "csv"
		now := time.Now()
		todayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())

		// By default (no --since), the top compact model summary covers today only,
		// so fast-path scanning only needs today's DBs + enough recent DBs for -n.
		compactTodayOnly := showCompact && !hasExplicitSince
		needAll := *limit <= 0 || *byModel || (showCompact && (hasExplicitSince || explicitAll))
		var fullScanSince time.Time
		if compactTodayOnly && !needAll {
			fullScanSince = todayStart
		}

		opts := source.QueryOptions{
			SourceMode:    *sourceMode,
			CustomDir:     *customDir,
			Limit:         *limit,
			NeedAll:       needAll,
			FullScanSince: fullScanSince,
			ModelFilter:   *modelFilter,
			Since:         since,
			Pricer:        pricer,
		}

		allRecords, stats, err := source.Scan(opts)
		if err != nil {
			return err
		}

		displayRecords := allRecords
		if *limit > 0 && len(displayRecords) > *limit {
			displayRecords = displayRecords[len(displayRecords)-*limit:]
		}
		if *desc {
			displayRecords = slices.Clone(displayRecords)
			slices.Reverse(displayRecords)
		}

		displaySummary := metrics.Aggregate("合计", displayRecords)
		var baseGroups []metrics.Summary
		var compactTotal int
		if showCompact {
			summaryRecords := allRecords
			if compactTodayOnly {
				summaryRecords = filterSince(allRecords, todayStart)
			}
			compactTotal = len(summaryRecords)
			baseGroups = metrics.GroupByBaseModel(summaryRecords)
		}
		var groups []metrics.Summary
		var fullSummary metrics.Summary
		if *byModel {
			groups = metrics.GroupByModel(allRecords)
			fullSummary = metrics.Aggregate("总计", allRecords)
		}

		rOpts := render.Options{
			Color:         useColor,
			Verbose:       *verbose,
			ShowSource:    *showSource,
			UsingCustomPx: pricer.UsingCustom(),
		}

		switch strings.ToLower(*format) {
		case "table":
			if showCompact {
				if len(baseGroups) > 0 {
					render.RenderCompactModelSummary(os.Stdout, baseGroups, compactTotal, rOpts)
				} else if compactTodayOnly {
					fmt.Fprintf(os.Stdout, "今日 (%s) 暂无模型调用记录\n\n", todayStart.Format("01-02"))
				}
			}
			render.RenderCallsTable(os.Stdout, displayRecords, displaySummary, rOpts)
			if *byModel {
				render.RenderByModelTable(os.Stdout, groups, fullSummary, rOpts)
			}
			printFooterNote(stats, pricer.UsingCustom(), *verbose, *watchDur > 0, useColor, compactTodayOnly)
		case "json":
			jsonGroups := groups
			if len(jsonGroups) == 0 {
				jsonGroups = baseGroups
			}
			return render.RenderJSON(os.Stdout, displayRecords, displaySummary, jsonGroups)
		case "csv":
			return render.RenderCSV(os.Stdout, displayRecords)
		default:
			return fmt.Errorf("未知 --format %q (支持 table, json, csv)", *format)
		}
		return nil
	}

	if *watchDur <= 0 {
		if err := runOnce(); err != nil {
			fmt.Fprintf(os.Stderr, "执行失败: %v\n", err)
			os.Exit(1)
		}
		return
	}

	ticker := time.NewTicker(*watchDur)
	defer ticker.Stop()
	for {
		fmt.Print("\x1b[2J\x1b[H")
		if err := runOnce(); err != nil {
			fmt.Fprintf(os.Stderr, "执行失败: %v\n", err)
		}
		<-ticker.C
	}
}

func filterSince(records []metrics.CallRecord, since time.Time) []metrics.CallRecord {
	var out []metrics.CallRecord
	for _, r := range records {
		if !r.Timestamp.Before(since) {
			out = append(out, r)
		}
	}
	return out
}

func printFooterNote(stats source.ScanStats, customPricing, verbose, watching, useColor, compactTodayOnly bool) {
	priceSrc := "内置参考单价估算 (--init-pricing 可自定义)"
	if customPricing {
		priceSrc = "自定义 pricing.json"
	}
	scopeNote := ""
	if compactTodayOnly {
		scopeNote = "顶部模型统计=今日(--since all看全量)；"
	}
	if verbose || watching {
		fmt.Fprintf(os.Stdout, "\n扫描 %d/%d 个会话库 (%d 条命中) 耗时 %s | %s首字=TTFT, 速度/延迟=流式tok/s / 总耗时 | 费用: %s\n",
			stats.DBsScanned, stats.DBsDiscovered, stats.RecordsFound,
			stats.Elapsed.Round(time.Millisecond), scopeNote, priceSrc)
		return
	}
	note := fmt.Sprintf("注: %s首字 = 首字延迟(TTFT)；速度/延迟 = 流式tok/s / 总延迟；输入 = 未缓存新增输入；费用按%s；耗时 %s",
		scopeNote, priceSrc, stats.Elapsed.Round(time.Millisecond))
	if useColor {
		fmt.Fprintf(os.Stdout, "\x1b[2m%s\x1b[0m\n", note)
	} else {
		fmt.Fprintln(os.Stdout, note)
	}
}

func isTerminal(f *os.File) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	st, err := f.Stat()
	if err != nil {
		return false
	}
	return (st.Mode() & os.ModeCharDevice) != 0
}

func parseSince(raw string) (time.Time, bool, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return time.Time{}, false, nil
	}
	if s == "all" {
		return time.Time{}, true, nil
	}
	now := time.Now()
	if s == "today" {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), false, nil
	}
	if s == "yesterday" {
		y := now.AddDate(0, 0, -1)
		return time.Date(y.Year(), y.Month(), y.Day(), 0, 0, 0, 0, now.Location()), false, nil
	}
	if strings.HasSuffix(s, "d") {
		days, err := strconv.Atoi(strings.TrimSuffix(s, "d"))
		if err == nil && days >= 0 {
			return now.AddDate(0, 0, -days), false, nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		return now.Add(-d), false, nil
	}
	for _, layout := range []string{"2006-01-02", "2006-01-02 15:04:05", time.RFC3339} {
		if t, err := time.ParseInLocation(layout, raw, now.Location()); err == nil {
			return t, false, nil
		}
	}
	return time.Time{}, false, fmt.Errorf("无法解析 %q (示例: today, 24h, 7d, all, 2026-11-24)", raw)
}
