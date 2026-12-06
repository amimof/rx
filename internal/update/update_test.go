package update

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNewer(t *testing.T) {
	for _, tt := range []struct {
		current, latest string
		want            bool
	}{
		{"0.4.0", "v0.5.0", true},
		{"v0.4.0", "v0.4.1", true},
		{"v0.4.0", "v1.0.0", true},
		{"v0.9.0", "v0.10.0", true},
		{"v0.4.0", "v0.4.0", false},
		{"v0.5.0", "v0.4.0", false},
		{"dev", "v0.5.0", false},
		{"v0.4.0-3-gabc123-dirty", "v0.5.0", false},
		{"v0.4.0", "v0.5.0-rc1", false},
		{"v0.4.0", "", false},
		{"v0.4", "v0.5.0", false},
		{"v+0.4.0", "v0.5.0", false},
	} {
		if got := Newer(tt.current, tt.latest); got != tt.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", tt.current, tt.latest, got, tt.want)
		}
	}
}

func TestState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "update.json")
	now := time.Now()
	if s := Load(path); !s.Stale(now) || s.Latest != "" {
		t.Fatalf("missing file: %+v, stale %v", s, s.Stale(now))
	}
	s := State{Checked: now.Add(-time.Hour), Latest: "v0.5.0"}
	if err := s.Save(path); err != nil {
		t.Fatal(err)
	}
	got := Load(path)
	if got.Latest != "v0.5.0" || !got.Checked.Equal(s.Checked) || got.Stale(now) {
		t.Fatalf("reloaded %+v, stale %v", got, got.Stale(now))
	}
	if !got.Stale(now.Add(TTL)) {
		t.Error("not stale after TTL")
	}
	if !(State{Checked: now.Add(time.Hour)}).Stale(now) {
		t.Error("a check in the future should be stale")
	}
	ents, _ := os.ReadDir(filepath.Dir(path))
	if len(ents) != 1 {
		t.Fatalf("temporary files left behind: %v", ents)
	}
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if s := Load(path); s.Latest != "" || !s.Checked.IsZero() {
		t.Fatalf("corrupt file: %+v", s)
	}
}

func server(t *testing.T, status int, body string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ua := r.Header.Get("User-Agent"); !strings.HasPrefix(ua, "rx/v0.") {
			t.Errorf("User-Agent = %q", ua)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestLatest(t *testing.T) {
	ctx := context.Background()
	got, err := Latest(ctx, http.DefaultClient, server(t, 200, `{"tag_name":"v0.5.0"}`), "v0.4.0")
	if err != nil || got != "v0.5.0" {
		t.Errorf("ok: %q, %v", got, err)
	}
	for name, url := range map[string]string{
		"404":       server(t, 404, `{"message":"Not Found"}`),
		"malformed": server(t, 200, `{nope`),
		"bad tag":   server(t, 200, `{"tag_name":"nightly"}`),
	} {
		if got, err := Latest(ctx, http.DefaultClient, url, "v0.4.0"); err == nil {
			t.Errorf("%s: got %q, want an error", name, got)
		}
	}
}

func TestCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.json")
	url := server(t, 200, `{"tag_name":"v0.5.0"}`)
	var got []string
	for v := range Check(context.Background(), path, url, "v0.4.0") {
		got = append(got, v)
	}
	if len(got) != 1 || got[0] != "v0.5.0" {
		t.Fatalf("Check sent %v", got)
	}
	if s := Load(path); s.Latest != "v0.5.0" || s.Stale(time.Now()) {
		t.Fatalf("saved %+v", s)
	}
	// Up to date: nothing is sent.
	for v := range Check(context.Background(), path, url, "v0.5.0") {
		t.Errorf("up to date, but got %q", v)
	}
}

// TestRefreshFailure checks that a failed request records the time and
// keeps the last known release, and that a cancelled one saves nothing.
func TestRefreshFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "update.json")
	old := State{Checked: time.Now().Add(-2 * TTL), Latest: "v0.5.0"}
	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	if _, err := Refresh(context.Background(), path, server(t, 500, ""), "v0.4.0"); err == nil {
		t.Fatal("want an error")
	}
	s := Load(path)
	if s.Latest != "v0.5.0" || s.Stale(time.Now()) {
		t.Fatalf("after failure: %+v", s)
	}

	if err := old.Save(path); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := Refresh(ctx, path, server(t, 200, `{"tag_name":"v0.6.0"}`), "v0.4.0"); err == nil {
		t.Fatal("cancelled: want an error")
	}
	if s := Load(path); !s.Checked.Equal(old.Checked) || s.Latest != old.Latest {
		t.Fatalf("cancelled check saved %+v", s)
	}
}
