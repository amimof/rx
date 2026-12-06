// Package update checks GitHub for a newer release of rx. The result is
// cached on disk, since rx starts on every key press: the editor shows the
// cached answer at once and refreshes it in the background once a day.
package update

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// URL is the GitHub API endpoint of rx's latest release.
const URL = "https://api.github.com/repos/amimof/rx/releases/latest"

// TTL is how long a check is trusted before it is made again.
const TTL = 24 * time.Hour

// Timeout limits a single request to GitHub.
const Timeout = 3 * time.Second

// State is the cached result of the last check.
type State struct {
	// Checked is when GitHub was last asked, whether or not it answered.
	Checked time.Time `json:"checked"`
	// Latest is the tag of the latest release, e.g. "v0.5.0", or "" if
	// GitHub never answered.
	Latest string `json:"latest,omitempty"`
}

// Load reads the state at path. A missing or unreadable file gives the
// zero State, which is stale.
func Load(path string) State {
	var s State
	data, err := os.ReadFile(path)
	if err != nil {
		return s
	}
	if json.Unmarshal(data, &s) != nil {
		return State{}
	}
	return s
}

// Save writes s to path through a temporary file, so shells saving at the
// same time can't leave a torn file.
func (s State) Save(path string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "update-*.tmp")
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// Stale reports whether the state is older than TTL at now.
func (s State) Stale(now time.Time) bool {
	return now.Sub(s.Checked) >= TTL || s.Checked.After(now)
}

// Latest asks url, a GitHub "latest release" endpoint, for the latest
// release's tag. current is sent in the User-Agent.
func Latest(ctx context.Context, client *http.Client, url, current string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "rx/"+current)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("%s: %s", url, resp.Status)
	}
	var r struct {
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return "", fmt.Errorf("%s: %w", url, err)
	}
	if _, ok := parse(r.TagName); !ok {
		return "", fmt.Errorf("%s: unexpected tag %q", url, r.TagName)
	}
	return r.TagName, nil
}

// Refresh asks url for the latest release and saves the result at path.
// A failed request still records the time, so an offline machine doesn't
// ask on every start, and keeps the last known release. A cancelled ctx
// saves nothing, since the check was abandoned rather than failed.
func Refresh(ctx context.Context, path, url, current string) (State, error) {
	s := Load(path)
	ctx, cancel := context.WithTimeout(ctx, Timeout)
	defer cancel()
	latest, err := Latest(ctx, http.DefaultClient, url, current)
	if errors.Is(err, context.Canceled) {
		return s, err
	}
	s.Checked = time.Now()
	if err == nil {
		s.Latest = latest
	}
	if serr := s.Save(path); err == nil {
		err = serr
	}
	return s, err
}

// Check refreshes the state at path in the background. The channel gets
// the latest release if it is newer than current, and is closed when the
// check is done.
func Check(ctx context.Context, path, url, current string) <-chan string {
	ch := make(chan string, 1)
	go func() {
		defer close(ch)
		s, err := Refresh(ctx, path, url, current)
		if err == nil && Newer(current, s.Latest) {
			ch <- s.Latest
		}
	}()
	return ch
}

// Release reports whether v is a plain release version such as "v0.4.0" or
// "0.4.0", as opposed to "dev", a prerelease or a git describe version.
// Only releases are compared with GitHub's.
func Release(v string) bool {
	_, ok := parse(v)
	return ok
}

// Newer reports whether latest is a later release than current. Versions
// that aren't plain releases are never newer or older.
func Newer(current, latest string) bool {
	c, ok := parse(current)
	if !ok {
		return false
	}
	l, ok := parse(latest)
	if !ok {
		return false
	}
	for i := range c {
		if l[i] != c[i] {
			return l[i] > c[i]
		}
	}
	return false
}

// parse splits "v1.2.3" or "1.2.3" into its numbers.
func parse(v string) ([3]int, bool) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(v, "v"), ".")
	if len(parts) != 3 {
		return out, false
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		// Atoi takes a sign, which a version doesn't have.
		if err != nil || p[0] == '+' || p[0] == '-' {
			return out, false
		}
		out[i] = n
	}
	return out, true
}
