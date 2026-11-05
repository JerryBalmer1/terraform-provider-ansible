package stream

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"unicode/utf8"
)

// pyKV is one key of an ordered JSON object.
type pyKV struct {
	Key   string
	Value any
}

// pyObject is a JSON object whose keys are written in slice order (Python
// dicts preserve insertion order).
type pyObject []pyKV

// pyDumps renders v the way Python's json.dumps(v) does with default
// arguments: separators ", " and ": ", ensure_ascii=True (every non-ASCII
// code point escaped as \uXXXX, astral planes as surrogate pairs), "/" not
// escaped. Go maps are written with sorted keys; pyObject keeps its order.
// Values that are not basic JSON types are first round-tripped through
// encoding/json.
func pyDumps(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := pyEncode(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func pyEncode(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if x {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case string:
		pyString(buf, x)
	case int:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
	case int8:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
	case int16:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
	case int32:
		buf.WriteString(strconv.FormatInt(int64(x), 10))
	case int64:
		buf.WriteString(strconv.FormatInt(x, 10))
	case uint:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint8:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint16:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint32:
		buf.WriteString(strconv.FormatUint(uint64(x), 10))
	case uint64:
		buf.WriteString(strconv.FormatUint(x, 10))
	case float32:
		return pyFloat(buf, float64(x))
	case float64:
		return pyFloat(buf, x)
	case json.Number:
		buf.WriteString(x.String())
	case pyObject:
		buf.WriteByte('{')
		for i, kv := range x {
			if i > 0 {
				buf.WriteString(", ")
			}
			pyString(buf, kv.Key)
			buf.WriteString(": ")
			if err := pyEncode(buf, kv.Value); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	case map[string]any:
		keys := make([]string, 0, len(x))
		for k := range x {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		obj := make(pyObject, len(keys))
		for i, k := range keys {
			obj[i] = pyKV{k, x[k]}
		}
		return pyEncode(buf, obj)
	case []any:
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteString(", ")
			}
			if err := pyEncode(buf, e); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case []string:
		buf.WriteByte('[')
		for i, e := range x {
			if i > 0 {
				buf.WriteString(", ")
			}
			pyString(buf, e)
		}
		buf.WriteByte(']')
	default:
		// Normalise anything else (structs, typed maps/slices) via
		// encoding/json into the generic types above.
		b, err := json.Marshal(x)
		if err != nil {
			return fmt.Errorf("stream: cannot encode %T: %w", v, err)
		}
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		var g any
		if err := dec.Decode(&g); err != nil {
			return err
		}
		return pyEncode(buf, g)
	}
	return nil
}

// pyFloat writes integral values as integers (a float64 that holds an
// integer almost always came from a JSON/HCL number meant as an int, and
// ansible-runner str()s kwargs such as forks onto the command line), and
// other values in shortest round-trip form.
func pyFloat(buf *bytes.Buffer, f float64) error {
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return fmt.Errorf("stream: cannot encode non-finite float %v", f)
	}
	if f == math.Trunc(f) && math.Abs(f) < 1e15 {
		buf.WriteString(strconv.FormatInt(int64(f), 10))
		return nil
	}
	buf.WriteString(strconv.FormatFloat(f, 'g', -1, 64))
	return nil
}

const hexDigits = "0123456789abcdef"

func pyString(buf *bytes.Buffer, s string) {
	buf.WriteByte('"')
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		switch {
		case r == '"':
			buf.WriteString(`\"`)
		case r == '\\':
			buf.WriteString(`\\`)
		case r == '\n':
			buf.WriteString(`\n`)
		case r == '\r':
			buf.WriteString(`\r`)
		case r == '\t':
			buf.WriteString(`\t`)
		case r == '\b':
			buf.WriteString(`\b`)
		case r == '\f':
			buf.WriteString(`\f`)
		case r < 0x20 || (r >= 0x7f && r <= 0xffff):
			// Python escapes DEL too under ensure_ascii.
			writeU(buf, r)
		case r > 0xffff:
			r -= 0x10000
			writeU(buf, 0xd800+(r>>10))
			writeU(buf, 0xdc00+(r&0x3ff))
		default:
			buf.WriteByte(byte(r))
		}
	}
	buf.WriteByte('"')
}

func writeU(buf *bytes.Buffer, r rune) {
	buf.WriteString(`\u`)
	buf.WriteByte(hexDigits[(r>>12)&0xf])
	buf.WriteByte(hexDigits[(r>>8)&0xf])
	buf.WriteByte(hexDigits[(r>>4)&0xf])
	buf.WriteByte(hexDigits[r&0xf])
}
