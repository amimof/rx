package highlight

import (
	"strings"
	"testing"
)

var names = map[Kind]string{
	None: "none", Command: "command", Precommand: "precommand", Keyword: "keyword", Option: "option",
	String: "string", Variable: "variable", Subst: "subst", Operator: "operator", Redirect: "redirect",
	Assign: "assign", Glob: "glob", Comment: "comment",
}

// part is a substring and the kind all of its bytes must have. Parts are
// found in order, each after the one before.
type part struct {
	text string
	kind Kind
}

func check(t *testing.T, shell, line string, parts ...part) {
	t.Helper()
	kinds := Line(line, shell)
	if len(kinds) != len(line) {
		t.Fatalf("%q: %d kinds for %d bytes", line, len(kinds), len(line))
	}
	at := 0
	for _, p := range parts {
		i := strings.Index(line[at:], p.text)
		if i < 0 {
			t.Fatalf("%q: no %q after byte %d", line, p.text, at)
		}
		i += at
		for j := i; j < i+len(p.text); j++ {
			if kinds[j] != p.kind {
				t.Errorf("%s %q: %q at byte %d is %s, want %s", shell, line, p.text, j, names[kinds[j]], names[p.kind])
				break
			}
		}
		at = i + len(p.text)
	}
}

func TestLine(t *testing.T) {
	for _, tt := range []struct {
		shell, line string
		parts       []part
	}{
		{"zsh", "kubectl get pods -n production --all", []part{
			{"kubectl", Command}, {"get", None}, {"pods", None}, {"-n", Option}, {"production", None}, {"--all", Option},
		}},
		{"zsh", "git log | grep fix && echo ok; ls &", []part{
			{"git", Command}, {"|", Operator}, {"grep", Command}, {"&&", Operator}, {"echo", Command}, {";", Operator}, {"ls", Command}, {"&", Operator},
		}},
		{"bash", `echo 'a b' "x $HOME y" $'\t' ${PATH:-/bin} $1`, []part{
			{"echo", Command}, {"'a b'", String}, {`"x `, String}, {"$HOME", Variable}, {` y"`, String},
			{`$'\t'`, String}, {"${PATH:-/bin}", Variable}, {"$1", Variable},
		}},
		{"zsh", `echo "$(git rev-parse "$ref")" $((1 + 2)) <(ls)`, []part{
			{"echo", Command}, {`"`, String}, {"$(", Subst}, {"git", Command}, {"rev-parse", None}, {`"`, String},
			{"$ref", Variable}, {`"`, String}, {")", Subst}, {`"`, String}, {"$((", Subst}, {"1 + 2", None}, {"))", Subst},
			{"<(", Subst}, {"ls", Command}, {")", Subst},
		}},
		{"bash", "for f in *.go; do\necho $f\ndone", []part{
			{"for", Keyword}, {"f", None}, {"in", Keyword}, {"*", Glob}, {".go", None}, {";", Operator},
			{"do", Keyword}, {"echo", Command}, {"$f", Variable}, {"done", Keyword},
		}},
		{"bash", "if [[ -f x ]]; then rm x; elif true; then :; else ls; fi", []part{
			{"if", Keyword}, {"[[", Keyword}, {"]]", Keyword}, {"then", Keyword}, {"rm", Command},
			{"elif", Keyword}, {"true", Command}, {"then", Keyword}, {"else", Keyword}, {"ls", Command}, {"fi", Keyword},
		}},
		{"bash", "while read l; do :; done < in.txt 2>&1 >> out", []part{
			{"while", Keyword}, {"read", Command}, {"do", Keyword}, {"done", Keyword}, {"<", Redirect},
			{"in.txt", None}, {"2>&", Redirect}, {"1", None}, {">>", Redirect},
		}},
		{"bash", "case $x in a) echo a ;; esac", []part{
			{"case", Keyword}, {"$x", Variable}, {"in", Keyword}, {"echo", Command}, {";;", Operator}, {"esac", Keyword},
		}},
		{"zsh", "sudo -u root systemctl restart nginx", []part{
			{"sudo", Precommand}, {"-u", Option}, {"root", None}, {"systemctl", Command}, {"restart", None},
		}},
		{"zsh", "env -i FOO=1 make test", []part{{"env", Precommand}, {"-i", Option}, {"make", Command}, {"test", None}}},
		{"zsh", "FOO=bar BAZ+=1 make", []part{{"FOO=", Assign}, {"bar", None}, {"BAZ+=", Assign}, {"make", Command}}},
		{"zsh", "ls -la # list it", []part{{"ls", Command}, {"-la", Option}, {"# list it", Comment}}},
		{"zsh", `git commit -m "fix: it" --author="Me"`, []part{
			{"git", Command}, {"-m", Option}, {`"fix: it"`, String}, {"--author=", Option}, {`"Me"`, String},
		}},
		{"zsh", "! { ls; } && (cd /tmp)", []part{
			{"!", Keyword}, {"{", Keyword}, {"ls", Command}, {"}", Keyword}, {"&&", Operator}, {"(", Keyword}, {"cd", Command}, {")", Keyword},
		}},
		{"zsh", "echo ${(k)aliases}", []part{{"echo", Command}, {"${(k)aliases}", Variable}}},
		{"bash", "cat <<EOF\nhello\nEOF", []part{{"cat", Command}, {"<<", Redirect}}},
		// fish keywords come before a command.
		{"fish", "test -f x; and rm x; or echo no", []part{
			{"test", Command}, {"-f", Option}, {";", Operator}, {"and", Keyword}, {"rm", Command}, {"or", Keyword}, {"echo", Command},
		}},
	} {
		check(t, tt.shell, tt.line, tt.parts...)
	}
}

// Lines the parser rejects are scanned word by word.
func TestLineFallback(t *testing.T) {
	for _, tt := range []struct {
		shell, line string
		parts       []part
	}{
		{"fish", "set -l d (date +%s); and echo $d", []part{
			{"set", Command}, {"-l", Option}, {"d", None}, {"(", Subst}, {"date", Command}, {"+%s", None}, {")", Subst},
			{";", Operator}, {"and", Keyword}, {"echo", Command}, {"$d", Variable},
		}},
		{"fish", "if test -n $x\n  echo yes\nend", []part{
			{"if", Keyword}, {"test", Command}, {"-n", Option}, {"$x", Variable}, {"echo", Command}, {"end", Keyword},
		}},
		{"zsh", `echo "unterminated $HOME`, []part{{"echo", Command}, {`"unterminated `, String}, {"$HOME", Variable}}},
		{"zsh", "grep 'it is | x' file | wc -l > out 2>&1 'oops", []part{
			{"grep", Command}, {"'it is | x'", String}, {"file", None}, {"|", Operator}, {"wc", Command}, {"-l", Option},
			{">", Redirect}, {"2", None}, {">&1", Redirect}, {"'oops", String},
		}},
		{"zsh", "FOO=1 sudo ls *.go $(pwd) 'oops", []part{
			{"FOO=", Assign}, {"sudo", Precommand}, {"ls", Command}, {"*", Glob}, {"$(", Subst}, {"pwd", None}, {")", Subst},
		}},
		{"fish", "echo (date) # it's (", []part{{"echo", Command}, {"(", Subst}, {"date", Command}, {")", Subst}, {"# it's (", Comment}}},
	} {
		check(t, tt.shell, tt.line, tt.parts...)
	}
}

func FuzzLine(f *testing.F) {
	for _, s := range []string{"for f in *; do echo $f; done", `echo "$(ls "$x")"`, "set x (date); and echo $x", "a 2>&1 | b ${c} 'd"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		for _, sh := range []string{"zsh", "bash", "fish"} {
			if got := Line(s, sh); len(got) != len(s) {
				t.Fatalf("%s %q: %d kinds", sh, s, len(got))
			}
		}
	})
}

// Every input yields exactly one kind per byte, whatever it is.
func TestLineLengths(t *testing.T) {
	for _, l := range []string{"", " ", "'", `"`, "$", "${", "$(", "\\", "a\\", "((", "))", "é ü", "a | | b", "<<", "#", "\n\n", "case x in", "for", "x=$(", "`a"} {
		for _, sh := range []string{"zsh", "bash", "fish"} {
			if got := Line(l, sh); len(got) != len(l) {
				t.Errorf("%s %q: %d kinds", sh, l, len(got))
			}
		}
	}
}
