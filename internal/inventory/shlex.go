package inventory

import "fmt"

// shlexSplit mirrors Python's shlex.split(s, comments=True, posix=True), which
// ansible uses to tokenise INI host lines:
//   - whitespace separates tokens;
//   - '...' is literal; "..." honours backslash before \ and " only;
//   - an unquoted backslash escapes the next character;
//   - an unquoted # starts a comment, even in the middle of a token.
func shlexSplit(s string) ([]string, error) {
	var (
		out    []string
		tok    []rune
		inTok  bool
		rs     = []rune(s)
		n      = len(rs)
		i      int
		commit = func() {
			if inTok {
				out = append(out, string(tok))
			}
			tok, inTok = tok[:0], false
		}
	)
	for i < n {
		c := rs[i]
		switch c {
		case ' ', '\t', '\r', '\n':
			commit()
			i++
		case '#':
			for i < n && rs[i] != '\n' {
				i++
			}
			commit()
		case '\'':
			inTok = true
			i++
			for i < n && rs[i] != '\'' {
				tok = append(tok, rs[i])
				i++
			}
			if i >= n {
				return nil, fmt.Errorf("no closing quotation")
			}
			i++
		case '"':
			inTok = true
			i++
			for i < n && rs[i] != '"' {
				if rs[i] == '\\' && i+1 < n && (rs[i+1] == '\\' || rs[i+1] == '"') {
					i++
				}
				tok = append(tok, rs[i])
				i++
			}
			if i >= n {
				return nil, fmt.Errorf("no closing quotation")
			}
			i++
		case '\\':
			inTok = true
			if i+1 >= n {
				return nil, fmt.Errorf("no escaped character")
			}
			tok = append(tok, rs[i+1])
			i += 2
		default:
			inTok = true
			tok = append(tok, c)
			i++
		}
	}
	commit()
	return out, nil
}
