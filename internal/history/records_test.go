package history

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDelete(t *testing.T) {
	for _, tt := range []struct {
		name    string
		del     Deleter
		in, cmd string
		want    string
		n       int
	}{
		{"zsh", DeleteZsh, fixture, "k get pods -n monitoring",
			strings.Replace(fixture, ": 1700000100:0;k get pods -n monitoring\n", "", 1), 1},
		{"zsh multi-line", DeleteZsh, fixture, "for f in a b; do\necho $f\ndone",
			strings.Replace(fixture, ": 1700000500:0;for f in a b; do\\\necho $f\\\ndone\n", "", 1), 1},
		{"zsh duplicates, plain format", DeleteZsh, "ls\ngit status\nls\n", "ls", "git status\n", 2},
		{"zsh metafied", DeleteZsh, "echo \x83\x89\nls\n", "echo \xa9", "ls\n", 1},
		{"zsh no trailing newline", DeleteZsh, ": 1:0;ls\n: 2:0;pwd", "pwd", ": 1:0;ls\n", 1},
		{"zsh no match", DeleteZsh, fixture, "nope", fixture, 0},
		{"bash plain", DeleteBash, "ls\ngit status\n\nls\n", "ls", "git status\n\n", 2},
		{"bash timestamps", DeleteBash, "#1\nls\n#2\nfor f in a b; do\necho $f\ndone\n#3\ngit status\n",
			"for f in a b; do\necho $f\ndone", "#1\nls\n#3\ngit status\n", 1},
		{"bash orphan timestamp kept", DeleteBash, "#1\n#2\nls\n#3\npwd\n", "ls", "#1\n#3\npwd\n", 1},
		{"fish", DeleteFish, "- cmd: ls\n  when: 1\n- cmd: git status\n  when: 2\n  paths:\n    - status\n- cmd: ls\n  when: 3\n",
			"ls", "- cmd: git status\n  when: 2\n  paths:\n    - status\n", 2},
		{"fish escaped", DeleteFish, "- cmd: echo a\\nb\n  when: 1\n- cmd: ls\n", "echo a\nb", "- cmd: ls\n", 1},
		{"fish preamble kept", DeleteFish, "# header\n- cmd: ls\n", "ls", "# header\n", 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			out, removed, n := tt.del([]byte(tt.in), ExactLine(tt.cmd))
			if string(out) != tt.want || n != tt.n {
				t.Fatalf("got %q (%d), want %q (%d)", out, n, tt.want, tt.n)
			}
			if n > 0 && !slices.Equal(removed, []string{tt.cmd}) {
				t.Errorf("removed %q", removed)
			}
		})
	}
}

// TestDeleteKeepsReading checks that what a deleter leaves reads as the
// same entries minus the deleted ones, for each format.
func TestDeleteKeepsReading(t *testing.T) {
	for _, tt := range []struct {
		name string
		read Reader
		del  Deleter
		in   string
	}{
		{"zsh", ReadZsh, DeleteZsh, fixture},
		{"bash", ReadBash, DeleteBash, "#1\nk get pods\n#2\nfor f in a; do\necho\ndone\n#3\nk get pods\n#4\nls\n"},
		{"fish", ReadFish, DeleteFish, "- cmd: k get pods\n  when: 1\n- cmd: ls\n  when: 2\n- cmd: k get pods\n  when: 3\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before, _ := tt.read(strings.NewReader(tt.in))
			gone := strings.HasPrefix
			out, _, _ := tt.del([]byte(tt.in), func(c string) bool { return gone(c, "k get pods") })
			after, _ := tt.read(bytes.NewReader(out))
			var want []Entry
			for _, e := range before {
				if !gone(e.Cmd, "k get pods") {
					want = append(want, e)
				}
			}
			if !slices.Equal(after, want) {
				t.Fatalf("after = %+v, want %+v", after, want)
			}
		})
	}
}

func TestSlotValue(t *testing.T) {
	c := classifier(t)
	es, _ := ReadZsh(strings.NewReader(fixture))
	c.Infer = Build(es, c)
	match := SlotValue(c, "kubectl", "namespace", "production")
	for cmd, want := range map[string]bool{
		"k get pods my-pod-123 -n production":         true,
		"kubectl get pods --namespace=production":     true,
		"kubectl get pods -n 'production'":            true,
		"ls | kubectl get pods -n production | wc -l": true,
		"k get pods -n monitoring":                    false,
		"k get pods production":                       false, // another slot
		"mytool --env production":                     false, // another command
	} {
		if got := match(cmd); got != want {
			t.Errorf("match(%q) = %v, want %v", cmd, got, want)
		}
	}
}

// TestDeleteSlotValue checks that deleting the lines behind a candidate
// and indexing what is left drops the candidate, and only it.
func TestDeleteSlotValue(t *testing.T) {
	c := classifier(t)
	es, _ := ReadZsh(strings.NewReader(fixture))
	x := Build(es, c)
	c.Infer = x
	out, removed, n := DeleteZsh([]byte(fixture), SlotValue(c, "kubectl", "namespace", "production"))
	if n != 2 || len(removed) != 2 {
		t.Fatalf("removed %q (%d)", removed, n)
	}
	es, _ = ReadZsh(bytes.NewReader(out))
	var vals []string
	for _, cd := range Build(es, c).Candidates("kubectl", "namespace", time.Unix(1700002000, 0)) {
		vals = append(vals, cd.Value)
	}
	slices.Sort(vals)
	if !slices.Equal(vals, []string{"kube-system", "monitoring"}) {
		t.Fatalf("namespaces left = %q", vals)
	}
}

func TestIndexForget(t *testing.T) {
	es, _ := ReadZsh(strings.NewReader(fixture))
	x := Build(es, classifier(t))
	x.Forget("kubectl", "namespace", "production")
	for _, cd := range x.Candidates("kubectl", "namespace", time.Now()) {
		if cd.Value == "production" {
			t.Fatal("production still a candidate")
		}
	}
	var nilIndex *Index
	nilIndex.Forget("kubectl", "namespace", "x")
	x.Forget("nope", "nope", "nope")
}

func TestRewrite(t *testing.T) {
	dir := t.TempDir()
	real := filepath.Join(dir, "real_history")
	if err := os.WriteFile(real, []byte("ls\npwd\nls\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "history")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	removed, n, err := Rewrite(link, DeleteZsh, ExactLine("ls"))
	if err != nil || n != 2 || !slices.Equal(removed, []string{"ls"}) {
		t.Fatalf("Rewrite = %q, %d, %v", removed, n, err)
	}
	if fi, err := os.Lstat(link); err != nil || fi.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("symlink replaced: %v", err)
	}
	data, _ := os.ReadFile(real)
	fi, _ := os.Stat(real)
	if string(data) != "pwd\n" || fi.Mode().Perm() != 0o640 {
		t.Fatalf("file %q, mode %v", data, fi.Mode().Perm())
	}
	// No match leaves the file alone.
	if _, n, err := Rewrite(link, DeleteZsh, ExactLine("nope")); err != nil || n != 0 {
		t.Fatalf("no match: %d, %v", n, err)
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 2 {
		t.Fatalf("temporary files left behind: %v", ents)
	}
	if _, _, err := Rewrite(filepath.Join(dir, "missing"), DeleteZsh, ExactLine("ls")); err == nil {
		t.Fatal("missing file: want an error")
	}
}

func TestDropCache(t *testing.T) {
	dir := t.TempDir()
	hf := filepath.Join(dir, "hist")
	if err := os.WriteFile(hf, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	cache := filepath.Join(dir, "cache")
	if _, err := Load(hf, cache, "s", ReadZsh, classifier(t)); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cacheFile(hf, cache, "s")); err != nil {
		t.Fatalf("no cache: %v", err)
	}
	DropCache(hf, cache, "s")
	if _, err := os.Stat(cacheFile(hf, cache, "s")); !os.IsNotExist(err) {
		t.Fatalf("cache still there: %v", err)
	}
	DropCache(hf, "", "s")
}
