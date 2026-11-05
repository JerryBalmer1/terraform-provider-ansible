package inventory

import (
	"fmt"
	"strconv"
	"strings"
	"unicode"
)

// parseINIValue mirrors ansible's InventoryModule._parse_value for INI
// inventories: try Python's ast.literal_eval and fall back to the raw string.
// Supported literals: ints (incl. 0x/0o/0b and underscores), floats,
// True/False/None, single/double/triple-quoted strings, lists, tuples (as
// lists) and dicts with string keys. Trailing `# comment` text is allowed
// after a complete literal, as in Python source.
func parseINIValue(s string) any {
	p := &litParser{s: s}
	p.skipSpace()
	v, err := p.value()
	if err != nil {
		return s
	}
	p.skipSpace()
	if p.i < len(p.s) {
		return s
	}
	return v
}

type litParser struct {
	s string
	i int
}

func (p *litParser) skipSpace() {
	for p.i < len(p.s) {
		c := p.s[p.i]
		switch c {
		case ' ', '\t', '\r', '\n':
			p.i++
		case '#':
			for p.i < len(p.s) && p.s[p.i] != '\n' {
				p.i++
			}
		default:
			return
		}
	}
}

func (p *litParser) value() (any, error) {
	if p.i >= len(p.s) {
		return nil, fmt.Errorf("eof")
	}
	c := p.s[p.i]
	switch {
	case c == '\'' || c == '"':
		return p.str()
	case c == '[' || c == '(':
		return p.seq()
	case c == '{':
		return p.dict()
	case c == '-' || c == '+' || c == '.' || (c >= '0' && c <= '9'):
		return p.number()
	case unicode.IsLetter(rune(c)) || c == '_':
		start := p.i
		for p.i < len(p.s) && (isIdent(p.s[p.i])) {
			p.i++
		}
		switch p.s[start:p.i] {
		case "True":
			return true, nil
		case "False":
			return false, nil
		case "None":
			return nil, nil
		}
		// String prefixes such as u'..' or r'..'.
		if p.i < len(p.s) && (p.s[p.i] == '\'' || p.s[p.i] == '"') {
			prefix := strings.ToLower(p.s[start:p.i])
			if prefix == "u" || prefix == "r" || prefix == "b" {
				raw := prefix == "r"
				v, err := p.strRaw(raw)
				return v, err
			}
		}
		return nil, fmt.Errorf("name %q", p.s[start:p.i])
	}
	return nil, fmt.Errorf("unexpected %q", c)
}

func isIdent(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func (p *litParser) number() (any, error) {
	start := p.i
	if p.s[p.i] == '-' || p.s[p.i] == '+' {
		p.i++
	}
	for p.i < len(p.s) {
		c := p.s[p.i]
		if isIdent(c) || c == '.' || ((c == '-' || c == '+') && (p.s[p.i-1] == 'e' || p.s[p.i-1] == 'E')) {
			p.i++
			continue
		}
		break
	}
	lit := strings.ReplaceAll(p.s[start:p.i], "_", "")
	// Python rejects decimal ints with leading zeros ("010") but accepts
	// "010.5" and "0e1" as floats.
	digits := strings.TrimLeft(lit, "+-")
	leadingZero := len(digits) > 1 && digits[0] == '0' && digits[1] >= '0' && digits[1] <= '9'
	if n, err := strconv.ParseInt(lit, 0, 64); err == nil {
		if leadingZero && strings.Trim(digits, "0") != "" {
			return nil, fmt.Errorf("leading zero")
		}
		return n, nil
	}
	if leadingZero && !strings.ContainsAny(lit, ".eE") {
		return nil, fmt.Errorf("leading zero")
	}
	if strings.ContainsAny(lit, "xXoObB") {
		return nil, fmt.Errorf("bad number")
	}
	f, err := strconv.ParseFloat(lit, 64)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func (p *litParser) str() (any, error) { return p.strRaw(false) }

func (p *litParser) strRaw(raw bool) (any, error) {
	q := p.s[p.i]
	triple := strings.HasPrefix(p.s[p.i:], strings.Repeat(string(q), 3))
	delim := string(q)
	if triple {
		delim = strings.Repeat(string(q), 3)
	}
	p.i += len(delim)
	var b strings.Builder
	for p.i < len(p.s) {
		if strings.HasPrefix(p.s[p.i:], delim) {
			p.i += len(delim)
			return b.String(), nil
		}
		c := p.s[p.i]
		if c == '\n' && !triple {
			return nil, fmt.Errorf("newline in string")
		}
		if c == '\\' && p.i+1 < len(p.s) {
			if raw {
				b.WriteByte(c)
				b.WriteByte(p.s[p.i+1])
				p.i += 2
				continue
			}
			p.i++
			e := p.s[p.i]
			p.i++
			switch e {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '0':
				b.WriteByte(0)
			case '\\', '\'', '"':
				b.WriteByte(e)
			case '\n':
			case 'x':
				if p.i+2 > len(p.s) {
					return nil, fmt.Errorf("bad \\x escape")
				}
				n, err := strconv.ParseUint(p.s[p.i:p.i+2], 16, 8)
				if err != nil {
					return nil, err
				}
				b.WriteRune(rune(n))
				p.i += 2
			default:
				b.WriteByte('\\')
				b.WriteByte(e)
			}
			continue
		}
		b.WriteByte(c)
		p.i++
	}
	return nil, fmt.Errorf("unterminated string")
}

func (p *litParser) seq() (any, error) {
	open := p.s[p.i]
	closer := byte(']')
	if open == '(' {
		closer = ')'
	}
	p.i++
	out := []any{}
	for {
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, fmt.Errorf("unterminated sequence")
		}
		if p.s[p.i] == closer {
			p.i++
			return out, nil
		}
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		p.skipSpace()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == closer {
			p.i++
			return out, nil
		}
		return nil, fmt.Errorf("expected , or %c", closer)
	}
}

func (p *litParser) dict() (any, error) {
	p.i++
	out := map[string]any{}
	for {
		p.skipSpace()
		if p.i >= len(p.s) {
			return nil, fmt.Errorf("unterminated dict")
		}
		if p.s[p.i] == '}' {
			p.i++
			return out, nil
		}
		k, err := p.value()
		if err != nil {
			return nil, err
		}
		var key string
		switch kk := k.(type) {
		case string:
			key = kk
		case int64:
			key = strconv.FormatInt(kk, 10)
		default:
			return nil, fmt.Errorf("unsupported dict key %T", k)
		}
		p.skipSpace()
		if p.i >= len(p.s) || p.s[p.i] != ':' {
			return nil, fmt.Errorf("expected %q", ":")
		}
		p.i++
		p.skipSpace()
		v, err := p.value()
		if err != nil {
			return nil, err
		}
		out[key] = v
		p.skipSpace()
		if p.i < len(p.s) && p.s[p.i] == ',' {
			p.i++
			continue
		}
		if p.i < len(p.s) && p.s[p.i] == '}' {
			p.i++
			return out, nil
		}
		return nil, fmt.Errorf("expected , or }")
	}
}
