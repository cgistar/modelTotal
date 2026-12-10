package proto

import (
	"testing"
	"time"
)

func appendVarint(dst []byte, v uint64) []byte {
	for v >= 0x80 {
		dst = append(dst, byte(v)|0x80)
		v >>= 7
	}
	return append(dst, byte(v))
}

func appendTag(dst []byte, fn uint64, wt uint64) []byte {
	return appendVarint(dst, (fn<<3)|wt)
}

func appendBytesField(dst []byte, fn uint64, val []byte) []byte {
	dst = appendTag(dst, fn, 2)
	dst = appendVarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func appendVarintField(dst []byte, fn uint64, val uint64) []byte {
	dst = appendTag(dst, fn, 0)
	return appendVarint(dst, val)
}

func encodeDuration(secs int64, nanos int32) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(secs))
	b = appendVarintField(b, 2, uint64(nanos))
	return b
}

func encodeTimestamp(secs int64, nanos int32) []byte {
	var b []byte
	b = appendVarintField(b, 1, uint64(secs))
	b = appendVarintField(b, 2, uint64(nanos))
	return b
}

func TestDecodeGenMeta(t *testing.T) {
	var usage []byte
	usage = appendVarintField(usage, 1, 1535)
	usage = appendVarintField(usage, 2, 2925)
	usage = appendVarintField(usage, 3, 918)
	usage = appendVarintField(usage, 5, 14756)
	usage = appendBytesField(usage, 7, []byte("resp-123"))
	usage = appendVarintField(usage, 9, 539)
	usage = appendVarintField(usage, 10, 379)

	var mapEntry []byte
	mapEntry = appendBytesField(mapEntry, 1, []byte("last_step_index"))
	mapEntry = appendBytesField(mapEntry, 2, []byte("5"))

	var inner []byte
	inner = appendVarintField(inner, 3, 1535)
	inner = appendBytesField(inner, 4, usage)
	inner = appendBytesField(inner, 11, encodeDuration(9, 5738208))
	inner = appendBytesField(inner, 12, encodeDuration(6, 363816667))
	inner = appendBytesField(inner, 19, []byte("gemini-4-neon"))
	inner = appendBytesField(inner, 20, mapEntry)
	inner = appendBytesField(inner, 21, []byte("Gemini 4 Neon (XHigh)"))

	var packedSteps []byte
	for _, idx := range []uint64{6, 7, 8, 9} {
		packedSteps = appendVarint(packedSteps, idx)
	}

	var top []byte
	top = appendBytesField(top, 2, packedSteps)
	top = appendBytesField(top, 1, inner)

	gm, err := DecodeGenMeta(top)
	if err != nil {
		t.Fatalf("DecodeGenMeta failed: %v", err)
	}
	if len(gm.StepIndices) != 4 || gm.StepIndices[0] != 6 || gm.StepIndices[3] != 9 {
		t.Fatalf("unexpected StepIndices: %v", gm.StepIndices)
	}
	if gm.ModelEnum != 1535 || gm.ModelSlug != "gemini-4-neon" || gm.ModelDisplay != "Gemini 4 Neon (XHigh)" {
		t.Fatalf("unexpected model fields: %+v", gm)
	}
	if gm.InputTokens != 2925 || gm.CacheRead != 14756 || gm.OutputTokens != 918 || gm.ThinkingTok != 539 || gm.TextTok != 379 {
		t.Fatalf("unexpected token counts: %+v", gm)
	}
	wantTTFT := 9*time.Second + 5738208*time.Nanosecond
	wantStream := 6*time.Second + 363816667*time.Nanosecond
	if gm.TTFT != wantTTFT || gm.StreamDur != wantStream {
		t.Fatalf("unexpected durations: ttft=%v stream=%v", gm.TTFT, gm.StreamDur)
	}
	if !gm.HasLastStep || gm.LastStepIndex != 5 {
		t.Fatalf("unexpected last_step_index: has=%v idx=%d", gm.HasLastStep, gm.LastStepIndex)
	}
}

func TestDecodeStepMetaAndError(t *testing.T) {
	var meta []byte
	meta = appendBytesField(meta, 1, encodeTimestamp(1795506652, 482225000))
	meta = appendBytesField(meta, 6, encodeTimestamp(1795506657, 817406000))
	meta = appendBytesField(meta, 7, encodeTimestamp(1795506667, 575506000))

	sm := DecodeStepMeta(meta)
	if sm.CreatedAt.Unix() != 1795506652 || sm.CreatedAt.Nanosecond() != 482225000 {
		t.Fatalf("unexpected CreatedAt: %v", sm.CreatedAt)
	}
	if sm.FirstTokenAt.Unix() != 1795506657 {
		t.Fatalf("unexpected FirstTokenAt: %v", sm.FirstTokenAt)
	}
	if sm.CompletedAt.Unix() != 1795506667 {
		t.Fatalf("unexpected CompletedAt: %v", sm.CompletedAt)
	}

	var errBuf []byte
	errBuf = appendBytesField(errBuf, 2, []byte("rate limit exceeded (429)"))
	if got := DecodeErrorMessage(errBuf); got != "rate limit exceeded (429)" {
		t.Fatalf("unexpected error msg: %q", got)
	}
}

func TestDecodeTruncatedSafe(t *testing.T) {
	if _, err := DecodeGenMeta([]byte{0x0a, 0xff}); err == nil {
		t.Fatal("expected error for truncated buffer")
	}
	_ = DecodeStepMeta([]byte{0x0a, 0x99, 0x80})
	_ = DecodeErrorMessage([]byte{0x12, 0x50})
}
