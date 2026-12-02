// Package highlight colors shell command lines by syntax, the way
// zsh-syntax-highlighting does in the prompt: command names, keywords,
// options, strings, variables, substitutions, operators and so on. It works
// on the text alone, so it never runs or looks up anything.
package highlight

import (
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// Kind is what a byte of a command line is part of.
type Kind uint8

// The kinds of text, after zsh-syntax-highlighting's main highlighter.
const (
	None Kind = iota
	// Command is a command name: the first word of a simple command.
	Command
	// Precommand runs the command after it, e.g. sudo or env.
	Precommand
	// Keyword is a reserved word or symbol, e.g. if, do, { or [[.
	Keyword
	// Option is an unquoted argument starting with "-".
	Option
	// String is a quoted string: '…', "…" or $'…'.
	String
	// Variable is a parameter expansion, e.g. $HOME or ${x:-y}.
	Variable
	// Subst delimits a command, process or arithmetic substitution.
	Subst
	// Operator separates commands: |, ||, &&, ; and &.
	Operator
	// Redirect is a redirection operator with its file descriptor.
	Redirect
	// Assign is the name and "=" of a variable assignment.
	Assign
	// Glob is a glob character in an unquoted word: * or ?.
	Glob
	// Comment is a comment, from # to the end of the line.
	Comment
)

// Kinds lists every kind but None.
var Kinds = []Kind{Command, Precommand, Keyword, Option, String, Variable, Subst, Operator, Redirect, Assign, Glob, Comment}

// precommands run the command that follows them, which is highlighted as a
// command too.
var precommands = map[string]bool{
	"sudo": true, "doas": true, "env": true, "exec": true, "command": true, "builtin": true,
	"nohup": true, "nice": true, "noglob": true, "time": true, "xargs": true,
}

// precommandValues are options of precommands that take a value, e.g.
// sudo -u root, so the value isn't taken for the command.
var precommandValues = map[string]bool{
	"-u": true, "-g": true, "-C": true, "-p": true, "-U": true, "-n": true,
	"-I": true, "-P": true, "-L": true, "-d": true, "-s": true, "-E": true,
}

// fishKeywords are fish's reserved words, which other shells' syntax reads
// as command names. The ones in fishBefore come before a command.
var (
	fishKeywords = map[string]bool{
		"and": true, "or": true, "not": true, "if": true, "else": true, "end": true, "while": true,
		"for": true, "in": true, "begin": true, "switch": true, "case": true, "function": true,
		"return": true, "break": true, "continue": true,
	}
	fishBefore = map[string]bool{"and": true, "or": true, "not": true, "if": true, "while": true, "else": true, "begin": true}
)

// Line returns the kind of each byte of line, a command line of shell
// ("zsh", "bash" or "fish"). Lines that don't parse, such as fish syntax
// or an unterminated quote, are scanned word by word instead.
func Line(line, shell string) []Kind {
	kinds := make([]Kind, len(line))
	langs := []syntax.LangVariant{syntax.LangBash}
	if shell == "zsh" {
		langs = append(langs, syntax.LangZsh)
	}
	for _, lang := range langs {
		if f := parse(line, lang); f != nil {
			h := &highlighter{line: line, kinds: kinds, fish: shell == "fish"}
			syntax.Walk(f, h.visit)
			return kinds
		}
	}
	scan(line, kinds, shell == "fish")
	return kinds
}

// parse parses line as lang, or returns nil if it can't. The parser panics
// on some malformed input (found by FuzzLine), which is treated as an
// error.
func parse(line string, lang syntax.LangVariant) (f *syntax.File) {
	defer func() {
		if recover() != nil {
			f = nil
		}
	}()
	p := syntax.NewParser(syntax.KeepComments(true), syntax.Variant(lang))
	f, err := p.Parse(strings.NewReader(line), "")
	if err != nil {
		return nil
	}
	return f
}

type highlighter struct {
	line  string
	kinds []Kind
	fish  bool
}

// paint sets bytes [from, to) to k. Later paints win, and syntax.Walk
// visits outer nodes first, so nested text keeps its own kind.
func (h *highlighter) paint(from, to int, k Kind) {
	from, to = max(from, 0), min(to, len(h.kinds))
	for i := from; i < to; i++ {
		h.kinds[i] = k
	}
}

// off returns the byte offset of p, clamped to the line: the parser may place
// the end of a node it recovered past it.
func (h *highlighter) off(p syntax.Pos) int { return min(int(p.Offset()), len(h.line)) }

// paintAt paints n bytes at p, if p is set.
func (h *highlighter) paintAt(p syntax.Pos, n int, k Kind) {
	if p.IsValid() {
		h.paint(h.off(p), h.off(p)+n, k)
	}
}

// keyword paints the reserved word at p: its letters, or a symbol such as
// "{", "[[" or "!".
func (h *highlighter) keyword(p syntax.Pos) {
	if !p.IsValid() {
		return
	}
	i := h.off(p)
	j := i
	for j < len(h.line) && (h.line[j] >= 'a' && h.line[j] <= 'z') {
		j++
	}
	if j == i {
		for j < len(h.line) && j-i < 2 && strings.IndexByte("{}[]!()", h.line[j]) >= 0 {
			j++
		}
	}
	h.paint(i, j, Keyword)
}

func (h *highlighter) visit(n syntax.Node) bool {
	switch n := n.(type) {
	case *syntax.Comment:
		h.paint(h.off(n.Pos()), h.off(n.End()), Comment)
	case *syntax.Stmt:
		if n.Negated {
			h.keyword(n.Position)
		}
		if n.Semicolon.IsValid() {
			i, j := h.off(n.Semicolon), h.off(n.Semicolon)
			for j < len(h.line) && j-i < 2 && strings.IndexByte(";&|", h.line[j]) >= 0 {
				j++
			}
			h.paint(i, j, Operator)
		}
	case *syntax.CallExpr:
		h.call(n)
	case *syntax.BinaryCmd:
		h.paintAt(n.OpPos, len(n.Op.String()), Operator)
	case *syntax.Redirect:
		if n.N != nil {
			h.paint(h.off(n.N.Pos()), h.off(n.N.End()), Redirect)
		}
		h.paintAt(n.OpPos, len(n.Op.String()), Redirect)
	case *syntax.Assign:
		if n.Name != nil && !n.Naked {
			end := h.off(n.Name.End()) + 1 // "="
			if n.Append {
				end++
			}
			h.paint(h.off(n.Name.Pos()), end, Assign)
		}
	case *syntax.IfClause:
		h.keyword(n.Position)
		h.keyword(n.ThenPos)
		h.keyword(n.FiPos)
	case *syntax.WhileClause:
		h.keyword(n.WhilePos)
		h.keyword(n.DoPos)
		h.keyword(n.DonePos)
	case *syntax.ForClause:
		h.keyword(n.ForPos)
		h.keyword(n.DoPos)
		h.keyword(n.DonePos)
		// The ";" before "do" belongs to no statement.
		if n.Loop != nil && n.DoPos.IsValid() {
			from, do := h.off(n.Loop.End()), h.off(n.DoPos)
			if i := strings.LastIndexByte(h.line[min(from, do):do], ';'); i >= 0 && from <= do {
				h.paint(from+i, from+i+1, Operator)
			}
		}
	case *syntax.WordIter:
		h.keyword(n.InPos)
	case *syntax.CaseClause:
		h.keyword(n.Case)
		h.keyword(n.In)
		h.keyword(n.Esac)
	case *syntax.CaseItem:
		h.paintAt(n.OpPos, len(n.Op.String()), Operator)
	case *syntax.Block:
		h.keyword(n.Lbrace)
		h.keyword(n.Rbrace)
	case *syntax.Subshell:
		h.paintAt(n.Lparen, 1, Keyword)
		h.paintAt(n.Rparen, 1, Keyword)
	case *syntax.TestClause:
		h.paintAt(n.Left, 2, Keyword)
		h.paintAt(n.Right, 2, Keyword)
	case *syntax.FuncDecl:
		if n.RsrvWord {
			h.keyword(n.Position)
		}
	case *syntax.TimeClause:
		h.paintAt(n.Time, len("time"), Precommand)
	case *syntax.CoprocClause:
		h.keyword(n.Coproc)
	case *syntax.DeclClause:
		h.paint(h.off(n.Variant.Pos()), h.off(n.Variant.End()), Command)
	case *syntax.LetClause:
		h.paintAt(n.Let, len("let"), Command)
	case *syntax.SglQuoted:
		h.paint(h.off(n.Pos()), h.off(n.End()), String)
	case *syntax.DblQuoted:
		h.paint(h.off(n.Pos()), h.off(n.End()), String)
	case *syntax.ParamExp:
		h.paint(h.off(n.Pos()), h.off(n.End()), Variable)
	case *syntax.CmdSubst:
		// The command inside is highlighted on its own.
		h.paint(h.off(n.Pos()), h.off(n.End()), None)
		if n.Backquotes {
			h.paintAt(n.Left, 1, Subst)
		} else {
			h.paintAt(n.Left, 2, Subst)
		}
		h.paintAt(n.Right, 1, Subst)
	case *syntax.ProcSubst:
		h.paint(h.off(n.Pos()), h.off(n.End()), None)
		h.paintAt(n.OpPos, 2, Subst)
		h.paintAt(n.Rparen, 1, Subst)
	case *syntax.ArithmExp:
		h.paint(h.off(n.Pos()), h.off(n.End()), None)
		if n.Bracket {
			h.paintAt(n.Left, 2, Subst)
			h.paintAt(n.Right, 1, Subst)
		} else {
			h.paintAt(n.Left, 3, Subst)
			h.paintAt(n.Right, 2, Subst)
		}
	case *syntax.ArithmCmd:
		h.paintAt(n.Left, 2, Keyword)
		h.paintAt(n.Right, 2, Keyword)
	case *syntax.Lit:
		// Glob characters outside quotes and expansions, which were
		// painted before their literals.
		for i := h.off(n.Pos()); i < h.off(n.End()) && i < len(h.line); i++ {
			if c := h.line[i]; (c == '*' || c == '?') && (h.kinds[i] == None || h.kinds[i] == Option) {
				h.kinds[i] = Glob
			}
		}
	}
	return true
}

// call paints a simple command's name, options, and the command run by a
// precommand such as sudo.
func (h *highlighter) call(c *syntax.CallExpr) {
	cmd := true    // the next plain word is a command
	value := false // the word is the value of a precommand's option
	for _, w := range c.Args {
		lit := w.Lit()
		from, to := h.off(w.Pos()), h.off(w.End())
		if from > to {
			continue
		}
		switch {
		case value:
			value = false
		case cmd && h.fish && fishKeywords[lit]:
			h.paint(from, to, Keyword)
			cmd = fishBefore[lit]
		case cmd && precommands[lit]:
			h.paint(from, to, Precommand)
		case cmd && lit != "" && (strings.HasPrefix(lit, "-") || strings.Contains(lit, "=")):
			// Options and assignments of a precommand, e.g. env -i FOO=1.
			if strings.HasPrefix(lit, "-") {
				h.paint(from, to, Option)
				value = precommandValues[lit]
			}
		case cmd:
			h.paint(from, to, Command)
			cmd = false
		case strings.HasPrefix(h.line[from:to], "-"):
			// Quoted parts of the option, e.g. --msg="x", are painted later.
			h.paint(from, to, Option)
		}
	}
}
