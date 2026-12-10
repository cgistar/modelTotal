package source

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"modeltotal/internal/metrics"
)

func pbVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func pbTag(dst []byte, fn, wt uint64) []byte { return pbVarint(dst, (fn<<3)|wt) }

func pbBytes(dst []byte, fn uint64, val []byte) []byte {
	dst = pbTag(dst, fn, 2)
	dst = pbVarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func pbUint(dst []byte, fn, val uint64) []byte {
	dst = pbTag(dst, fn, 0)
	return pbVarint(dst, val)
}

func TestScanSyntheticSQLiteDB(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "conv-test-1.db")

	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(`
		PRAGMA journal_mode=WAL;
		CREATE TABLE steps (idx INTEGER PRIMARY KEY, step_type INTEGER, status INTEGER, metadata BLOB, error_details BLOB);
		CREATE INDEX idx_steps_step_type ON steps(step_type);
		CREATE TABLE gen_metadata (idx INTEGER PRIMARY KEY, data BLOB, size INTEGER DEFAULT 0);
	`)
	if err != nil {
		t.Fatal(err)
	}

	tsSec := time.Date(2026, 11, 24, 7, 50, 52, 0, time.UTC).Unix()
	var stepMeta []byte
	var tsMsg []byte
	tsMsg = pbUint(tsMsg, 1, uint64(tsSec))
	tsMsg = pbUint(tsMsg, 2, 500000000)
	stepMeta = pbBytes(stepMeta, 1, tsMsg)

	if _, err := db.Exec(`INSERT INTO steps(idx, step_type, status, metadata, error_details) VALUES (1, 15, 3, ?, NULL)`, stepMeta); err != nil {
		t.Fatal(err)
	}

	var usage, ttft, stream, inner, genBlob []byte
	usage = pbUint(usage, 2, 1000)
	usage = pbUint(usage, 3, 500)
	usage = pbUint(usage, 5, 4000)
	ttft = pbUint(ttft, 1, 2)
	stream = pbUint(stream, 1, 5)
	inner = pbBytes(inner, 4, usage)
	inner = pbBytes(inner, 11, ttft)
	inner = pbBytes(inner, 12, stream)
	inner = pbBytes(inner, 19, []byte("gemini-4-neon"))
	inner = pbBytes(inner, 21, []byte("Gemini 4 Neon (XHigh)"))
	genBlob = pbBytes(genBlob, 2, []byte{1})
	genBlob = pbBytes(genBlob, 1, inner)

	if _, err := db.Exec(`INSERT INTO gen_metadata(idx, data, size) VALUES (0, ?, 0)`, genBlob); err != nil {
		t.Fatal(err)
	}
	db.Close()

	pricer, err := metrics.NewPricer("")
	if err != nil {
		t.Fatal(err)
	}

	recs, stats, err := Scan(QueryOptions{
		CustomDir: tmp,
		Limit:     10,
		Pricer:    pricer,
	})
	if err != nil {
		t.Fatalf("Scan failed: %v", err)
	}
	if stats.DBsDiscovered != 1 || stats.DBsScanned != 1 || len(recs) != 1 {
		t.Fatalf("unexpected scan stats=%+v recs=%d", stats, len(recs))
	}
	r := recs[0]
	if r.Result != "OK" || r.Model != "Gemini 4 Neon (XHigh)" || r.InputTokens != 1000 || r.CacheReadTokens != 4000 || r.OutputTokens != 500 {
		t.Fatalf("unexpected record: %+v", r)
	}
	if r.CacheHitRate < 79.9 || r.CacheHitRate > 80.1 {
		t.Fatalf("unexpected CacheHitRate: %v", r.CacheHitRate)
	}
	if r.TokensPerSec < 99.9 || r.TokensPerSec > 100.1 {
		t.Fatalf("unexpected TokensPerSec: %v", r.TokensPerSec)
	}
}
