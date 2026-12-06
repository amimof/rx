package main

import (
	"context"
	"path/filepath"
	"time"

	"github.com/amimof/rx/internal/config"
	"github.com/amimof/rx/internal/update"
)

// updatePath is the file the last update check is cached in, or "" if
// there is no cache directory.
func updatePath() string {
	if d := cacheDir(); d != "" {
		return filepath.Join(d, "update.json")
	}
	return ""
}

// checksUpdates reports whether rx asks GitHub for newer releases: only
// for release builds, and only if cfg allows it.
func checksUpdates(cfg *config.Config) bool {
	return cfg.UpdateCheck && update.Release(version) && updatePath() != ""
}

// cachedLatest returns the newer release the last check found, or "".
func cachedLatest(cfg *config.Config) string {
	if !checksUpdates(cfg) {
		return ""
	}
	if s := update.Load(updatePath()); update.Newer(version, s.Latest) {
		return s.Latest
	}
	return ""
}

// updates returns the newer release the last check found, and if that
// check is stale, a channel that gets a newer release from a check started
// in the background. A session starts at most one check.
func (s *session) updates() (string, <-chan string) {
	latest := cachedLatest(s.cfg)
	if !checksUpdates(s.cfg) || s.checked || !update.Load(updatePath()).Stale(time.Now()) {
		return latest, nil
	}
	s.checked = true
	return latest, update.Check(context.Background(), updatePath(), update.URL, version)
}

// versionNote is added to --version: " (v0.5.0 available)" when the last
// check found a newer release, else "".
func versionNote() string {
	cfg, err := config.Load(cfgFile)
	if err != nil {
		return ""
	}
	if latest := cachedLatest(cfg); latest != "" {
		return " (" + latest + " available)"
	}
	return ""
}
