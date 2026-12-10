package proto

import (
	"errors"
	"strconv"
	"time"
	"unicode/utf8"
)

var (
	ErrTruncated = errors.New("protobuf: truncated input")
	ErrInvalid   = errors.New("protobuf: invalid wire data")
)

// GenMeta holds decoded fields from Antigravity's gen_metadata.data protobuf blob.
type GenMeta struct {
	StepIndices   []int64
	ModelEnum     uint64
	ModelSlug     string
	ModelDisplay  string
	InputTokens   int64
	OutputTokens  int64
	CacheRead     int64
	ThinkingTok   int64
	TextTok       int64
	TTFT          time.Duration
	StreamDur     time.Duration
	LastStepIndex int64
	HasLastStep   bool
	RequestID     string
	ResponseID    string
}

// StepMeta holds decoded timestamps from steps.metadata protobuf blob.
type StepMeta struct {
	CreatedAt    time.Time
	FirstTokenAt time.Time
	CompletedAt  time.Time
}

// Usage holds token usage submessage fields (gen_metadata.f1.f4 / f1.f17.f2).
type Usage struct {
	ModelEnum    uint64
	InputTokens  int64
	OutputTokens int64
	CacheRead    int64
	ThinkingTok  int64
	TextTok      int64
	ResponseID   string
}

func readVarint(buf []byte, pos int) (uint64, int, error) {
	var val uint64
	var shift uint
	for pos < len(buf) {
		b := buf[pos]
		pos++
		val |= uint64(b&0x7f) << shift
		if b&0x80 == 0 {
			return val, pos, nil
		}
		shift += 7
		if shift >= 64 {
			return 0, pos, ErrInvalid
		}
	}
	return 0, pos, ErrTruncated
}

func skipField(buf []byte, pos int, wireType uint64) (int, error) {
	switch wireType {
	case 0: // varint
		_, next, err := readVarint(buf, pos)
		return next, err
	case 1: // 64-bit
		if pos+8 > len(buf) {
			return pos, ErrTruncated
		}
		return pos + 8, nil
	case 2: // length-delimited
		l, next, err := readVarint(buf, pos)
		if err != nil {
			return next, err
		}
		if l > uint64(len(buf)-next) {
			return next, ErrTruncated
		}
		return next + int(l), nil
	case 5: // 32-bit
		if pos+4 > len(buf) {
			return pos, ErrTruncated
		}
		return pos + 4, nil
	default:
		return pos, ErrInvalid
	}
}

func readBytes(buf []byte, pos int) ([]byte, int, error) {
	l, next, err := readVarint(buf, pos)
	if err != nil {
		return nil, next, err
	}
	if l > uint64(len(buf)-next) {
		return nil, next, ErrTruncated
	}
	return buf[next : next+int(l)], next + int(l), nil
}

// DecodePackedVarints decodes a packed repeated varint buffer into int64 values.
func DecodePackedVarints(buf []byte) ([]int64, error) {
	var out []int64
	pos := 0
	for pos < len(buf) {
		v, next, err := readVarint(buf, pos)
		if err != nil {
			return out, err
		}
		out = append(out, int64(v))
		pos = next
	}
	return out, nil
}

// DecodeDuration decodes a google.protobuf.Duration (f1=seconds, f2=nanos).
func DecodeDuration(buf []byte) time.Duration {
	var secs, nanos int64
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		if wt == 0 {
			v, n2, err := readVarint(buf, pos)
			if err != nil {
				break
			}
			pos = n2
			switch fn {
			case 1:
				secs = int64(v)
			case 2:
				nanos = int64(int32(v))
			}
		} else {
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				break
			}
		}
	}
	d := time.Duration(secs)*time.Second + time.Duration(nanos)*time.Nanosecond
	if d < 0 {
		return 0
	}
	return d
}

// DecodeTimestamp decodes a google.protobuf.Timestamp (f1=seconds, f2=nanos).
func DecodeTimestamp(buf []byte) time.Time {
	var secs, nanos int64
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		if wt == 0 {
			v, n2, err := readVarint(buf, pos)
			if err != nil {
				break
			}
			pos = n2
			switch fn {
			case 1:
				secs = int64(v)
			case 2:
				nanos = int64(int32(v))
			}
		} else {
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				break
			}
		}
	}
	if secs <= 0 {
		return time.Time{}
	}
	return time.Unix(secs, nanos)
}

func decodeUsage(buf []byte) Usage {
	var u Usage
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		switch {
		case wt == 0:
			v, n2, err := readVarint(buf, pos)
			if err != nil {
				return u
			}
			pos = n2
			switch fn {
			case 1:
				u.ModelEnum = v
			case 2:
				u.InputTokens = int64(v)
			case 3:
				u.OutputTokens = int64(v)
			case 5:
				u.CacheRead = int64(v)
			case 9:
				u.ThinkingTok = int64(v)
			case 10:
				u.TextTok = int64(v)
			}
		case wt == 2 && (fn == 7 || fn == 11 || fn == 12):
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return u
			}
			pos = n2
			if u.ResponseID == "" {
				u.ResponseID = string(raw)
			}
		default:
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				return u
			}
		}
	}
	return u
}

func decodeMapEntry(buf []byte) (string, string) {
	var k, v string
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		if wt == 2 && (fn == 1 || fn == 2) {
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				break
			}
			pos = n2
			if fn == 1 {
				k = string(raw)
			} else {
				v = string(raw)
			}
		} else {
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				break
			}
		}
	}
	return k, v
}

func decodeGenMetaInner(buf []byte, gm *GenMeta) {
	var primaryUsage, fallbackUsage Usage
	var hasPrimary, hasFallback bool

	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next

		switch {
		case fn == 3 && wt == 0:
			v, n2, err := readVarint(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			gm.ModelEnum = v
		case fn == 4 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			primaryUsage = decodeUsage(raw)
			hasPrimary = true
		case fn == 11 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			gm.TTFT = DecodeDuration(raw)
		case fn == 12 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			gm.StreamDur = DecodeDuration(raw)
		case fn == 17 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			// f17.f2 is a mirror Usage submessage
			p2 := 0
			for p2 < len(raw) {
				t2, nx2, err := readVarint(raw, p2)
				if err != nil {
					break
				}
				p2 = nx2
				if t2>>3 == 2 && t2&7 == 2 {
					uRaw, nx3, err := readBytes(raw, p2)
					if err != nil {
						break
					}
					p2 = nx3
					fallbackUsage = decodeUsage(uRaw)
					hasFallback = true
				} else {
					p2, err = skipField(raw, p2, t2&7)
					if err != nil {
						break
					}
				}
			}
		case fn == 19 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			gm.ModelSlug = string(raw)
		case fn == 20 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			k, v := decodeMapEntry(raw)
			switch k {
			case "last_step_index":
				if idx, err := strconv.ParseInt(v, 10, 64); err == nil {
					gm.LastStepIndex = idx
					gm.HasLastStep = true
				}
			case "request_id":
				gm.RequestID = v
			}
		case fn == 21 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return
			}
			pos = n2
			gm.ModelDisplay = string(raw)
		default:
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				return
			}
		}
	}

	u := primaryUsage
	if !hasPrimary && hasFallback {
		u = fallbackUsage
	}
	if hasPrimary || hasFallback {
		gm.InputTokens = u.InputTokens
		gm.OutputTokens = u.OutputTokens
		gm.CacheRead = u.CacheRead
		gm.ThinkingTok = u.ThinkingTok
		gm.TextTok = u.TextTok
		gm.ResponseID = u.ResponseID
		if gm.ModelEnum == 0 {
			gm.ModelEnum = u.ModelEnum
		}
	}
}

// DecodeGenMeta parses a raw gen_metadata.data protobuf blob.
func DecodeGenMeta(buf []byte) (GenMeta, error) {
	var gm GenMeta
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			return gm, err
		}
		fn, wt := tag>>3, tag&7
		pos = next
		switch {
		case fn == 1 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return gm, err
			}
			pos = n2
			decodeGenMetaInner(raw, &gm)
		case fn == 2 && wt == 2:
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				return gm, err
			}
			pos = n2
			if idxs, err := DecodePackedVarints(raw); err == nil {
				gm.StepIndices = append(gm.StepIndices, idxs...)
			}
		case fn == 2 && wt == 0:
			v, n2, err := readVarint(buf, pos)
			if err != nil {
				return gm, err
			}
			pos = n2
			gm.StepIndices = append(gm.StepIndices, int64(v))
		default:
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				return gm, err
			}
		}
	}
	return gm, nil
}

// DecodeStepMeta parses timestamps from a raw steps.metadata protobuf blob.
func DecodeStepMeta(buf []byte) StepMeta {
	var sm StepMeta
	var f7, f8, f32 time.Time
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		if wt == 2 && (fn == 1 || fn == 6 || fn == 7 || fn == 8 || fn == 32) {
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				break
			}
			pos = n2
			ts := DecodeTimestamp(raw)
			switch fn {
			case 1:
				sm.CreatedAt = ts
			case 6:
				sm.FirstTokenAt = ts
			case 7:
				f7 = ts
			case 8:
				f8 = ts
			case 32:
				f32 = ts
			}
		} else {
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				break
			}
		}
	}
	switch {
	case !f7.IsZero():
		sm.CompletedAt = f7
	case !f8.IsZero():
		sm.CompletedAt = f8
	case !f32.IsZero():
		sm.CompletedAt = f32
	}
	return sm
}

// DecodeErrorMessage extracts a short human-readable message from steps.error_details.
func DecodeErrorMessage(buf []byte) string {
	if len(buf) == 0 {
		return ""
	}
	var f1, f2, f3 string
	pos := 0
	for pos < len(buf) {
		tag, next, err := readVarint(buf, pos)
		if err != nil {
			break
		}
		fn, wt := tag>>3, tag&7
		pos = next
		if wt == 2 && (fn == 1 || fn == 2 || fn == 3) {
			raw, n2, err := readBytes(buf, pos)
			if err != nil {
				break
			}
			pos = n2
			if utf8.Valid(raw) {
				s := string(raw)
				switch fn {
				case 1:
					f1 = s
				case 2:
					f2 = s
				case 3:
					f3 = s
				}
			}
		} else {
			pos, err = skipField(buf, pos, wt)
			if err != nil {
				break
			}
		}
	}
	for _, s := range []string{f2, f3, f1} {
		if s != "" {
			return s
		}
	}
	return ""
}
