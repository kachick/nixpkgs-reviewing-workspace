package shellwords

import (
	"errors"
	"strings"
)

var (
	ErrUnmatchedSingleQuote = errors.New("unmatched single quote")
	ErrUnmatchedDoubleQuote = errors.New("unmatched double quote")
	ErrTrailingBackslash    = errors.New("trailing backslash")
)

// Split splits a POSIX shell-like string into arguments without performing
// variable expansion or command substitution, matching Ruby's Shellwords.split.
func Split(input string) ([]string, error) {
	var args []string
	var cur strings.Builder
	inToken := false
	inSingle := false
	inDouble := false

	for i := 0; i < len(input); i++ {
		c := input[i]

		switch {
		case inSingle:
			if c == '\'' {
				inSingle = false
			} else {
				cur.WriteByte(c)
			}

		case inDouble:
			switch c {
			case '"':
				inDouble = false
			case '\\':
				if i+1 >= len(input) {
					return nil, ErrUnmatchedDoubleQuote
				}
				next := input[i+1]
				switch next {
				case '"', '\\', '$', '`':
					cur.WriteByte(next)
					i++
				case '\n':
					i++
				default:
					cur.WriteByte('\\')
					cur.WriteByte(next)
					i++
				}
			default:
				cur.WriteByte(c)
			}

		default:
			switch c {
			case ' ', '\t', '\n', '\r':
				if inToken {
					args = append(args, cur.String())
					cur.Reset()
					inToken = false
				}
			case '\'':
				inSingle = true
				inToken = true
			case '"':
				inDouble = true
				inToken = true
			case '\\':
				if i+1 >= len(input) {
					return nil, ErrTrailingBackslash
				}
				next := input[i+1]
				i++
				if next == '\n' {
					continue
				}
				cur.WriteByte(next)
				inToken = true
			default:
				cur.WriteByte(c)
				inToken = true
			}
		}
	}

	if inSingle {
		return nil, ErrUnmatchedSingleQuote
	}
	if inDouble {
		return nil, ErrUnmatchedDoubleQuote
	}
	if inToken {
		args = append(args, cur.String())
	}

	return args, nil
}
