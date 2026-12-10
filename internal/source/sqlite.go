package source

import (
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"modeltotal/internal/metrics"
	"modeltotal/internal/proto"
)

// QueryOptions controls which databases and records are scanned.
type QueryOptions struct {
	SourceMode    string    // "all" (default: app+cli+ide), "app", "cli", "ide"
	CustomDir     string    // optional explicit .db file or directory
	Limit         int       // max latest records to return (0 = unlimited)
	NeedAll       bool      // true when full scan is required (e.g., --by-model or --all)
	FullScanSince time.Time // in fast-path mode, do not early-exit while remaining DBs may contain records >= FullScanSince
	ModelFilter   string    // case-insensitive substring match against model display/slug
	Since         time.Time // exclude calls before Since
	Pricer        *metrics.Pricer
}

// ScanStats reports diagnostic counts about the scan.
type ScanStats struct {
	DBsDiscovered int
	DBsScanned    int
	RecordsFound  int
	Elapsed       time.Duration
}

type dbFile struct {
	Path           string
	Source         string
	ConversationID string
	EffectiveMtime time.Time
}

type stepInfo struct {
	Status   int
	Meta     proto.StepMeta
	ErrorMsg string
}

// DiscoverDBFiles locates Antigravity conversation SQLite DBs sorted by effective mtime descending.
func DiscoverDBFiles(mode, customDir string) ([]dbFile, error) {
	var files []dbFile

	if customDir != "" {
		info, err := os.Stat(customDir)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", customDir, err)
		}
		if !info.IsDir() {
			files = append(files, makeDBFile(customDir, "custom", info.ModTime()))
		} else {
			patterns := []string{
				filepath.Join(customDir, "*.db"),
				filepath.Join(customDir, "conversations", "*.db"),
			}
			seen := make(map[string]struct{})
			for _, pat := range patterns {
				matches, _ := filepath.Glob(pat)
				for _, m := range matches {
					if _, ok := seen[m]; ok {
						continue
					}
					if filepath.Base(m) == "conversation_summaries.db" {
						continue
					}
					seen[m] = struct{}{}
					if st, err := os.Stat(m); err == nil && !st.IsDir() {
						files = append(files, makeDBFile(m, "custom", st.ModTime()))
					}
				}
			}
		}
	} else {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("resolve home directory: %w", err)
		}
		type target struct {
			label string
			dir   string
		}
		var targets []target
		switch strings.ToLower(strings.TrimSpace(mode)) {
		case "", "all":
			targets = []target{
				{label: "app", dir: filepath.Join(home, ".gemini", "antigravity", "conversations")},
				{label: "cli", dir: filepath.Join(home, ".gemini", "antigravity-cli", "conversations")},
				{label: "ide", dir: filepath.Join(home, ".gemini", "antigravity-ide", "conversations")},
			}
		case "app":
			targets = []target{{label: "app", dir: filepath.Join(home, ".gemini", "antigravity", "conversations")}}
		case "cli":
			targets = []target{{label: "cli", dir: filepath.Join(home, ".gemini", "antigravity-cli", "conversations")}}
		case "ide":
			targets = []target{{label: "ide", dir: filepath.Join(home, ".gemini", "antigravity-ide", "conversations")}}
		default:
			return nil, fmt.Errorf("unknown --source %q (expected all, app, cli, or ide)", mode)
		}

		for _, t := range targets {
			matches, err := filepath.Glob(filepath.Join(t.dir, "*.db"))
			if err != nil {
				continue
			}
			for _, m := range matches {
				st, err := os.Stat(m)
				if err != nil || st.IsDir() {
					continue
				}
				files = append(files, makeDBFile(m, t.label, st.ModTime()))
			}
		}
	}

	sort.Slice(files, func(i, j int) bool {
		return files[i].EffectiveMtime.After(files[j].EffectiveMtime)
	})
	return files, nil
}

func makeDBFile(path, src string, baseMtime time.Time) dbFile {
	eff := baseMtime
	if walSt, err := os.Stat(path + "-wal"); err == nil && walSt.ModTime().After(eff) {
		eff = walSt.ModTime()
	}
	base := filepath.Base(path)
	convID := strings.TrimSuffix(base, filepath.Ext(base))
	return dbFile{
		Path:           path,
		Source:         src,
		ConversationID: convID,
		EffectiveMtime: eff,
	}
}

// Scan reads model invocation records matching opts.
// Results are returned sorted by Timestamp ascending (oldest -> newest).
func Scan(opts QueryOptions) ([]metrics.CallRecord, ScanStats, error) {
	t0 := time.Now()
	files, err := DiscoverDBFiles(opts.SourceMode, opts.CustomDir)
	if err != nil {
		return nil, ScanStats{}, err
	}

	stats := ScanStats{DBsDiscovered: len(files)}
	if len(files) == 0 {
		stats.Elapsed = time.Since(t0)
		return nil, stats, nil
	}

	// Filter out DBs whose latest write is strictly older than opts.Since (with 2-minute clock buffer).
	if !opts.Since.IsZero() {
		cutoff := opts.Since.Add(-2 * time.Minute)
		filtered := files[:0]
		for _, f := range files {
			if !f.EffectiveMtime.Before(cutoff) {
				filtered = append(filtered, f)
			}
		}
		files = filtered
	}

	modelFilter := strings.ToLower(strings.TrimSpace(opts.ModelFilter))
	fastPath := opts.Limit > 0 && !opts.NeedAll

	var records []metrics.CallRecord
	if fastPath {
		records, stats.DBsScanned = scanFastPath(files, opts, modelFilter)
	} else {
		records, stats.DBsScanned = scanConcurrent(files, opts, modelFilter)
	}

	// Sort ascending by Timestamp, breaking ties deterministically by ConversationID + GenIndex.
	sort.Slice(records, func(i, j int) bool {
		if !records[i].Timestamp.Equal(records[j].Timestamp) {
			return records[i].Timestamp.Before(records[j].Timestamp)
		}
		if records[i].ConversationID != records[j].ConversationID {
			return records[i].ConversationID < records[j].ConversationID
		}
		return records[i].GenIndex < records[j].GenIndex
	})

	stats.RecordsFound = len(records)
	stats.Elapsed = time.Since(t0)
	return records, stats, nil
}

func scanFastPath(files []dbFile, opts QueryOptions, modelFilter string) ([]metrics.CallRecord, int) {
	var all []metrics.CallRecord
	scanned := 0

	// Phase 1: if FullScanSince is set, scan all DBs with mtime >= FullScanSince-2m concurrently.
	startIdx := 0
	if !opts.FullScanSince.IsZero() {
		cutoff := opts.FullScanSince.Add(-2 * time.Minute)
		for startIdx < len(files) && !files[startIdx].EffectiveMtime.Before(cutoff) {
			startIdx++
		}
		if startIdx > 0 {
			recs, n := scanConcurrent(files[:startIdx], opts, modelFilter)
			all = append(all, recs...)
			scanned += n
			if len(all) >= opts.Limit && startIdx < len(files) {
				sort.Slice(all, func(a, b int) bool {
					return all[a].Timestamp.After(all[b].Timestamp)
				})
				nthTime := all[opts.Limit-1].Timestamp
				if files[startIdx].EffectiveMtime.Add(2 * time.Minute).Before(nthTime) {
					return all, scanned
				}
			}
		}
	}

	// Phase 2: scan remaining DBs in small parallel batches until Limit is satisfied.
	const batchSize = 4
	for i := startIdx; i < len(files); i += batchSize {
		end := i + batchSize
		if end > len(files) {
			end = len(files)
		}
		recs, n := scanConcurrent(files[i:end], opts, modelFilter)
		all = append(all, recs...)
		scanned += n

		if len(all) >= opts.Limit && end < len(files) {
			sort.Slice(all, func(a, b int) bool {
				return all[a].Timestamp.After(all[b].Timestamp)
			})
			nthTime := all[opts.Limit-1].Timestamp
			if files[end].EffectiveMtime.Add(2 * time.Minute).Before(nthTime) {
				break
			}
		}
	}
	return all, scanned
}

func scanConcurrent(files []dbFile, opts QueryOptions, modelFilter string) ([]metrics.CallRecord, int) {
	workers := runtime.NumCPU()
	if workers > 8 {
		workers = 8
	}
	if workers < 1 {
		workers = 1
	}
	if len(files) < workers {
		workers = len(files)
	}

	jobs := make(chan dbFile, len(files))
	for _, f := range files {
		jobs <- f
	}
	close(jobs)

	var (
		mu      sync.Mutex
		wg      sync.WaitGroup
		all     []metrics.CallRecord
		scanned int
	)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var local []metrics.CallRecord
			localScanned := 0
			for f := range jobs {
				localScanned++
				recs, err := readSingleDB(f, opts.Pricer)
				if err != nil {
					continue
				}
				for _, r := range recs {
					if matchRecord(r, opts.Since, modelFilter) {
						local = append(local, r)
					}
				}
			}
			mu.Lock()
			all = append(all, local...)
			scanned += localScanned
			mu.Unlock()
		}()
	}

	wg.Wait()
	return all, scanned
}

func matchRecord(r metrics.CallRecord, since time.Time, modelFilter string) bool {
	if !since.IsZero() && r.Timestamp.Before(since) {
		return false
	}
	if modelFilter != "" {
		if !strings.Contains(strings.ToLower(r.Model), modelFilter) &&
			!strings.Contains(strings.ToLower(r.ModelSlug), modelFilter) {
			return false
		}
	}
	return true
}

func sqliteReadOnlyDSN(path string) string {
	absPath, err := filepath.Abs(path)
	if err != nil {
		absPath = path
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     filepath.ToSlash(absPath),
		RawQuery: "mode=ro&_pragma=busy_timeout(1000)&_pragma=query_only(ON)",
	}
	return u.String()
}

func readSingleDB(f dbFile, pricer *metrics.Pricer) ([]metrics.CallRecord, error) {
	db, err := sql.Open("sqlite", sqliteReadOnlyDSN(f.Path))
	if err != nil {
		return nil, err
	}
	defer db.Close()
	db.SetMaxOpenConns(1)

	type rawGen struct {
		idx  int
		meta proto.GenMeta
	}

	rows, err := db.Query("SELECT idx, data FROM gen_metadata ORDER BY idx ASC")
	if err != nil {
		// Gracefully ignore DBs without gen_metadata table.
		return nil, nil
	}
	var gens []rawGen
	for rows.Next() {
		var idx int
		var data []byte
		if err := rows.Scan(&idx, &data); err != nil {
			continue
		}
		gm, err := proto.DecodeGenMeta(data)
		if err != nil {
			continue
		}
		gens = append(gens, rawGen{idx: idx, meta: gm})
	}
	rows.Close()

	if len(gens) == 0 {
		return nil, nil
	}

	// Read PLANNER_RESPONSE steps (step_type = 15, indexed by idx_steps_step_type).
	stepMap := make(map[int64]stepInfo, len(gens))
	sRows, err := db.Query("SELECT idx, status, metadata, error_details FROM steps WHERE step_type = 15")
	if err == nil {
		for sRows.Next() {
			var idx int64
			var status int
			var metaBlob, errBlob []byte
			if err := sRows.Scan(&idx, &status, &metaBlob, &errBlob); err != nil {
				continue
			}
			stepMap[idx] = stepInfo{
				Status:   status,
				Meta:     proto.DecodeStepMeta(metaBlob),
				ErrorMsg: proto.DecodeErrorMessage(errBlob),
			}
		}
		sRows.Close()
	}

	// Resolve any referenced step indices that weren't step_type=15 (rare fallback).
	var missing []int64
	missingSeen := make(map[int64]struct{})
	for _, g := range gens {
		targetIdx, ok := primaryStepIdx(g.meta)
		if !ok {
			continue
		}
		if _, exists := stepMap[targetIdx]; !exists {
			if _, queued := missingSeen[targetIdx]; !queued {
				missingSeen[targetIdx] = struct{}{}
				missing = append(missing, targetIdx)
			}
		}
	}
	for _, idx := range missing {
		var status int
		var metaBlob, errBlob []byte
		if err := db.QueryRow("SELECT status, metadata, error_details FROM steps WHERE idx = ?", idx).Scan(&status, &metaBlob, &errBlob); err == nil {
			stepMap[idx] = stepInfo{
				Status:   status,
				Meta:     proto.DecodeStepMeta(metaBlob),
				ErrorMsg: proto.DecodeErrorMessage(errBlob),
			}
		}
	}

	records := make([]metrics.CallRecord, 0, len(gens))
	for _, g := range gens {
		gm := g.meta
		var (
			si      stepInfo
			hasStep bool
		)
		if targetIdx, ok := primaryStepIdx(gm); ok {
			si, hasStep = stepMap[targetIdx]
		}

		// Timestamp: prefer step CreatedAt -> CompletedAt - latency -> DB effective mtime.
		ts := si.Meta.CreatedAt
		ttft := gm.TTFT
		streamDur := gm.StreamDur
		totalLat := ttft + streamDur

		if totalLat <= 0 && !si.Meta.CreatedAt.IsZero() && !si.Meta.CompletedAt.IsZero() {
			if diff := si.Meta.CompletedAt.Sub(si.Meta.CreatedAt); diff > 0 {
				totalLat = diff
				if ttft <= 0 && !si.Meta.FirstTokenAt.IsZero() && si.Meta.FirstTokenAt.After(si.Meta.CreatedAt) {
					ttft = si.Meta.FirstTokenAt.Sub(si.Meta.CreatedAt)
				}
				if streamDur <= 0 && !si.Meta.FirstTokenAt.IsZero() && si.Meta.CompletedAt.After(si.Meta.FirstTokenAt) {
					streamDur = si.Meta.CompletedAt.Sub(si.Meta.FirstTokenAt)
				}
			}
		}

		if ts.IsZero() {
			if !si.Meta.CompletedAt.IsZero() {
				ts = si.Meta.CompletedAt.Add(-totalLat)
			} else {
				ts = f.EffectiveMtime
			}
		}

		modelName := gm.ModelDisplay
		if modelName == "" {
			modelName = gm.ModelSlug
		}
		if modelName == "" {
			modelName = fmt.Sprintf("model-%d", gm.ModelEnum)
		}

		// Only treat step status as authoritative when step came from StepIndices (not fallback LastStepIndex).
		linkedDirect := len(gm.StepIndices) > 0 && hasStep
		result := metrics.MapStepStatus(si.Status, linkedDirect, gm.OutputTokens, si.ErrorMsg)

		rec := metrics.CallRecord{
			Timestamp:       ts.Local(),
			Source:          f.Source,
			ConversationID:  f.ConversationID,
			GenIndex:        g.idx,
			Model:           modelName,
			ModelSlug:       gm.ModelSlug,
			ModelEnum:       gm.ModelEnum,
			Result:          result,
			ErrorMsg:        si.ErrorMsg,
			TTFT:            ttft,
			StreamDuration:  streamDur,
			TotalLatency:    totalLat,
			InputTokens:     gm.InputTokens,
			CacheReadTokens: gm.CacheRead,
			OutputTokens:    gm.OutputTokens,
			ThinkingTokens:  gm.ThinkingTok,
			TextTokens:      gm.TextTok,
		}
		rec.ComputeDerived(pricer)
		records = append(records, rec)
	}

	return records, nil
}

func primaryStepIdx(gm proto.GenMeta) (int64, bool) {
	if len(gm.StepIndices) > 0 {
		return gm.StepIndices[0], true
	}
	if gm.HasLastStep {
		return gm.LastStepIndex, true
	}
	return 0, false
}
