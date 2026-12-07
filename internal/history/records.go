package history

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/amimof/rx/internal/parse"
	"github.com/amimof/rx/internal/spec"
)

// record is a span of a history file, data[start:end], and the entry it
// holds. Records cover the file without gaps, so dropping some and joining
// the rest leaves every other byte as it was. A record without an entry
// holds lines that belong to no command, e.g. fish's preamble.
type record struct {
	start, end int
	entry      Entry
	ok         bool
}

// splitter splits a whole history file into records.
type splitter func(data []byte) []record

// lines calls fn with each line of data, without its line ending, and the
// offsets of the line including it.
func lines(data []byte, fn func(line string, start, end int)) {
	for start := 0; start < len(data); {
		end := len(data)
		if i := bytes.IndexByte(data[start:], '\n'); i >= 0 {
			end = start + i + 1
		}
		l := strings.TrimSuffix(strings.TrimSuffix(string(data[start:end]), "\n"), "\r")
		fn(l, start, end)
		start = end
	}
}

// entries returns the entries the records hold.
func entries(recs []record) []Entry {
	var out []Entry
	for _, r := range recs {
		if r.ok {
			out = append(out, r.entry)
		}
	}
	return out
}

// splitZsh splits a zsh history file in plain or EXTENDED_HISTORY format.
// zsh escapes embedded newlines with a trailing backslash.
func splitZsh(data []byte) []record {
	var out []record
	cont := false
	lines(data, func(raw string, start, end int) {
		line := string(unmetafy([]byte(raw)))
		if cont && len(out) > 0 {
			cur := &out[len(out)-1]
			cur.entry.Cmd += "\n" + line
			cur.end = end
		} else {
			e := Entry{Cmd: line}
			// ": 1700000000:0;cmd"
			if t, cmd, ok := zshExtended(line); ok {
				e = Entry{Time: t, Cmd: cmd}
			}
			out = append(out, record{start: start, end: end, entry: e, ok: true})
		}
		cur := &out[len(out)-1]
		cont = strings.HasSuffix(cur.entry.Cmd, "\\")
		if cont {
			cur.entry.Cmd = strings.TrimSuffix(cur.entry.Cmd, "\\")
		}
	})
	return out
}

// splitBash splits a bash history file. Without HISTTIMEFORMAT every line
// is a command. With it, bash writes a "#<unix time>" line before each
// command, and the lines up to the next timestamp are one command
// (multi-line commands saved with lithist).
func splitBash(data []byte) []record {
	var out []record
	// stamped is set by a timestamp line: the following lines up to the
	// next timestamp belong to one entry, which open says has begun.
	stamped, open := false, false
	lines(data, func(line string, start, end int) {
		if t, ok := bashTimestamp(line); ok {
			// The timestamp starts the record of the command that follows.
			out = append(out, record{start: start, end: end, entry: Entry{Time: t}})
			stamped, open = true, false
			return
		}
		switch {
		case stamped && open:
			cur := &out[len(out)-1]
			cur.entry.Cmd += "\n" + line
			cur.end = end
		case stamped && len(out) > 0 && !out[len(out)-1].ok:
			cur := &out[len(out)-1]
			cur.entry.Cmd, cur.ok, cur.end = line, true, end
			open = true
		default:
			out = append(out, record{start: start, end: end, entry: Entry{Cmd: line}, ok: true})
		}
	})
	return out
}

// splitFish splits a fish history file. Each entry starts with a
// "- cmd: <command>" line, followed by "  when: <unix time>" and an
// optional "  paths:" list. fish escapes backslashes and newlines in the
// command. Lines before the first entry belong to none.
func splitFish(data []byte) []record {
	var out []record
	lines(data, func(line string, start, end int) {
		if cmd, ok := strings.CutPrefix(line, "- cmd: "); ok {
			out = append(out, record{start: start, end: end, entry: Entry{Cmd: unescapeFish(cmd)}, ok: true})
			return
		}
		if len(out) == 0 {
			out = append(out, record{start: start, end: end})
			return
		}
		cur := &out[len(out)-1]
		cur.end = end
		if ts, ok := strings.CutPrefix(line, "  when: "); ok && cur.ok {
			if t, err := parseInt(ts); err == nil {
				cur.entry.Time = t
			}
		}
	})
	return out
}

// A Deleter removes the entries whose command match accepts from data, a
// whole history file, leaving the rest of it byte for byte. It returns the
// distinct commands removed, in file order, and how many entries were.
type Deleter func(data []byte, match func(cmd string) bool) (out []byte, removed []string, n int)

// Deleters for each shell's history format.
var (
	DeleteZsh  = deleter(splitZsh)
	DeleteBash = deleter(splitBash)
	DeleteFish = deleter(splitFish)
)

func deleter(split splitter) Deleter {
	return func(data []byte, match func(string) bool) ([]byte, []string, int) {
		var out []byte
		var removed []string
		n := 0
		for _, r := range split(data) {
			if r.ok && match(r.entry.Cmd) {
				n++
				if !slices.Contains(removed, r.entry.Cmd) {
					removed = append(removed, r.entry.Cmd)
				}
				continue
			}
			out = append(out, data[r.start:r.end]...)
		}
		if n == 0 {
			return data, nil, 0
		}
		return out, removed, n
	}
}

// ExactLine matches the history entries of line, as history search lists
// them: compared without surrounding space.
func ExactLine(line string) func(string) bool {
	line = strings.TrimSpace(line)
	return func(cmd string) bool { return strings.TrimSpace(cmd) == line }
}

// SlotValue matches the history entries that give the command name's slot
// key the value, classified with c as Build classifies them, so it matches
// exactly the entries behind a history candidate. c's Infer should be the
// index the candidate came from.
func SlotValue(c spec.Classifier, name, key, value string) func(string) bool {
	return func(cmd string) bool {
		l := parse.Parse(cmd)
		for i := range l.Segments {
			if c.Resolve(l.Segments[i].Words[0].Value) != name {
				continue
			}
			for _, s := range c.Classify(l, i).Slots {
				if s.Key == key && s.Value == value {
					return true
				}
			}
		}
		return false
	}
}

// Rewrite removes the entries match accepts from the history file at path
// with del. The file is replaced through a temporary file with the same
// mode, so a reader never sees half of it; a symlink is followed and kept.
// It returns the distinct commands removed and how many entries were.
func Rewrite(path string, del Deleter, match func(string) bool) ([]string, int, error) {
	if p, err := filepath.EvalSymlinks(path); err == nil {
		path = p
	}
	fi, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, err
	}
	out, removed, n := del(data, match)
	if n == 0 {
		return nil, 0, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rx-history-*.tmp")
	if err != nil {
		return nil, 0, err
	}
	_, err = tmp.Write(out)
	if err == nil {
		err = tmp.Chmod(fi.Mode().Perm())
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		os.Remove(tmp.Name())
		return nil, 0, err
	}
	return removed, n, nil
}
