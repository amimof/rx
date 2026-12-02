package highlight

import "strings"

// shKeywords are the reserved words of sh, bash and zsh. The ones in
// shBefore come before a command.
var (
	shKeywords = map[string]bool{
		"if": true, "then": true, "else": true, "elif": true, "fi": true, "for": true, "while": true,
		"until": true, "do": true, "done": true, "case": true, "esac": true, "in": true,
		"select": true, "function": true, "!": true, "{": true, "}": true, "[[": true, "]]": true,
	}
	shBefore = map[string]bool{
		"if": true, "then": true, "else": true, "elif": true, "while": true, "until": true, "do": true,
		"!": true, "{": true,
	}
)

// scan highlights a line the parser rejects, word by word: quotes,
// expansions, operators that start a new command, the first word of each
// command, options and comments.
func scan(line string, kinds []Kind, fish bool) {
	paint := func(from, to int, k Kind) {
		for i := from; i < to && i < len(kinds); i++ {
			kinds[i] = k
		}
	}
	cmd, value := true, false
	for i := 0; i < len(line); {
		c := line[i]
		switch {
		case c == ' ' || c == '\t':
			i++
		case c == '\n':
			cmd = true
			i++
		case c == '#' && (i == 0 || isSpace(line[i-1])):
			j := strings.IndexByte(line[i:], '\n')
			if j < 0 {
				j = len(line) - i
			}
			paint(i, i+j, Comment)
			i += j
		case strings.IndexByte(";|&", c) >= 0:
			j := i + 1
			for j < len(line) && j-i < 2 && strings.IndexByte(";|&", line[j]) >= 0 {
				j++
			}
			paint(i, j, Operator)
			cmd, i = true, j
		case c == '<' || c == '>':
			j := i + 1
			for j < len(line) && strings.IndexByte("<>&-0123456789", line[j]) >= 0 {
				j++
			}
			paint(i, j, Redirect)
			i = j
		case c == '(':
			// A fish command substitution, or a subshell.
			paint(i, i+1, Subst)
			cmd = true
			i++
		case c == ')':
			paint(i, i+1, Subst)
			i++
		default:
			j := scanWord(line, i, nil)
			w := line[i:j]
			switch {
			case value:
				value = false
			case cmd && fish && fishKeywords[w]:
				paint(i, j, Keyword)
				cmd = fishBefore[w]
			case cmd && !fish && shKeywords[w]:
				paint(i, j, Keyword)
				cmd = shBefore[w]
			case cmd && precommands[w]:
				paint(i, j, Precommand)
			case cmd && strings.HasPrefix(w, "-"):
				paint(i, j, Option)
				value = precommandValues[w]
			case cmd && assignment(w) > 0:
				paint(i, i+assignment(w), Assign)
			case cmd:
				paint(i, j, Command)
				cmd = false
			case strings.HasPrefix(w, "-"):
				paint(i, j, Option)
			}
			scanWord(line, i, kinds)
			i = j
		}
	}
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\n' }

// assignment returns the length of "NAME=" at the start of w, or 0.
func assignment(w string) int {
	for i := 0; i < len(w); i++ {
		c := w[i]
		switch {
		case c == '=' && i > 0:
			return i + 1
		case c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || i > 0 && c >= '0' && c <= '9':
		default:
			return 0
		}
	}
	return 0
}

// scanWord returns the end of the word starting at i, which runs to an
// unquoted space or operator. With kinds, it paints the word's strings,
// expansions and globs.
func scanWord(line string, i int, kinds []Kind) int {
	paint := func(from, to int, k Kind) {
		if kinds == nil {
			return
		}
		for p := from; p < to && p < len(kinds); p++ {
			kinds[p] = k
		}
	}
	for i < len(line) {
		c := line[i]
		switch {
		case isSpace(c) || strings.IndexByte(";|&<>()", c) >= 0:
			return i
		case c == '\\':
			i = min(i+2, len(line))
		case c == '\'':
			j := strings.IndexByte(line[i+1:], '\'')
			end := len(line)
			if j >= 0 {
				end = i + j + 2
			}
			paint(i, end, String)
			i = end
		case c == '"':
			end := len(line)
			for j := i + 1; j < len(line); j++ {
				if line[j] == '\\' {
					j++
					continue
				}
				if line[j] == '"' {
					end = j + 1
					break
				}
			}
			paint(i, end, String)
			for j := i + 1; j < end; j++ {
				if line[j] == '\\' {
					j++
					continue
				}
				if line[j] == '$' {
					e := dollar(line[:end], j, paint)
					j = e - 1
				}
			}
			i = end
		case c == '$':
			i = dollar(line, i, paint)
		case c == '*' || c == '?':
			paint(i, i+1, Glob)
			i++
		default:
			i++
		}
	}
	return i
}

// dollar paints the expansion at i, which starts with "$", and returns its
// end.
func dollar(line string, i int, paint func(int, int, Kind)) int {
	j := i + 1
	switch {
	case j >= len(line):
		return j
	case line[j] == '{':
		e := strings.IndexByte(line[j:], '}')
		end := len(line)
		if e >= 0 {
			end = j + e + 1
		}
		paint(i, end, Variable)
		return end
	case line[j] == '(':
		// The inner command is left plain; only the delimiters are marked.
		depth, k := 0, j
		for ; k < len(line); k++ {
			if line[k] == '(' {
				depth++
			} else if line[k] == ')' {
				if depth--; depth == 0 {
					break
				}
			}
		}
		paint(i, j+1, Subst)
		paint(j+1, k, None)
		if k < len(line) {
			paint(k, k+1, Subst)
			return k + 1
		}
		return k
	case strings.IndexByte("?#@*$!-0123456789", line[j]) >= 0:
		paint(i, j+1, Variable)
		return j + 1
	}
	for j < len(line) && (line[j] == '_' || line[j] >= 'a' && line[j] <= 'z' || line[j] >= 'A' && line[j] <= 'Z' || line[j] >= '0' && line[j] <= '9') {
		j++
	}
	if j > i+1 {
		paint(i, j, Variable)
	}
	return j
}
