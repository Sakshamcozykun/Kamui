package search

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// DefaultCacheTTL is how long cached search results remain valid before a
// repeat lookup searches live sources again.
const DefaultCacheTTL = 10 * time.Minute

// CacheScope identifies the source set and result shaping parameters so
// incompatible queries (for example, different --section, --max, or --limit
// options, or deduped vs un-deduped commands) do not collide in the cache.
type CacheScope struct {
	Command     string `json:"command,omitempty"`
	Section     string `json:"section,omitempty"`
	Max         int    `json:"max,omitempty"`
	Limit       int    `json:"limit,omitempty"`
	NoDedupe    bool   `json:"no_dedupe,omitempty"`
	MovieFilter bool   `json:"movie_filter,omitempty"`
	MovieYear   int    `json:"movie_year,omitempty"`
	Catalogue   string `json:"-"` // compared against the stored entry, not hashed into the filename
}

type cacheEntry struct {
	Query     string     `json:"query"`
	Scope     CacheScope `json:"scope,omitempty"`
	Catalogue string     `json:"catalogue,omitempty"`
	CachedAt  time.Time  `json:"cached_at"`
	Results   []Result   `json:"results"`
}

// Cache stores search results per normalized query on disk with a TTL and an
// injectable clock for testing. An empty Dir disables caching.
type Cache struct {
	Dir string
	TTL time.Duration
	Now func() time.Time
}

// NewCache returns a Cache storing entries in dir with DefaultCacheTTL and
// time.Now. An empty dir disables caching.
func NewCache(dir string) *Cache {
	return &Cache{
		Dir: dir,
		TTL: DefaultCacheTTL,
		Now: time.Now,
	}
}

func (c *Cache) now() time.Time {
	if c != nil && c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Cache) ttl() time.Duration {
	if c != nil && c.TTL > 0 {
		return c.TTL
	}
	return DefaultCacheTTL
}

func cleanScope(scope CacheScope) CacheScope {
	scope.Section = strings.ToLower(strings.TrimSpace(scope.Section))
	scope.Catalogue = ""
	return scope
}

// Key returns the cache key (filename stem) for scope and query. Queries that
// normalize to the same string share a key.
func Key(scope CacheScope, query string) string {
	norm := NormalizeQuery(query)
	if norm == "" {
		return ""
	}
	payload, err := json.Marshal(struct {
		Scope CacheScope `json:"scope"`
		Query string     `json:"query"`
	}{
		Scope: cleanScope(scope),
		Query: norm,
	})
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func (c *Cache) entryPath(scope CacheScope, query string) string {
	if c == nil || c.Dir == "" {
		return ""
	}
	key := Key(scope, query)
	if key == "" {
		return ""
	}
	return filepath.Join(c.Dir, key+".json")
}

// Load reads cached results for scope and query if present, unexpired, and
// matching scope.Catalogue. It returns the cached results, their age, and
// whether a valid cache hit was found.
func (c *Cache) Load(scope CacheScope, query string) ([]Result, time.Duration, bool) {
	path := c.entryPath(scope, query)
	if path == "" {
		return nil, 0, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, 0, false
	}
	var entry cacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		_ = os.Remove(path)
		return nil, 0, false
	}

	norm := NormalizeQuery(query)
	expectedScope := cleanScope(scope)
	if entry.Query != norm || entry.Scope != expectedScope || entry.Catalogue != scope.Catalogue {
		_ = os.Remove(path)
		return nil, 0, false
	}
	if entry.CachedAt.IsZero() {
		_ = os.Remove(path)
		return nil, 0, false
	}

	age := c.now().Sub(entry.CachedAt)
	if age < 0 || age >= c.ttl() {
		_ = os.Remove(path)
		return nil, 0, false
	}
	return entry.Results, age, true
}

// Save stores results under the normalized query key in c.Dir.
func (c *Cache) Save(scope CacheScope, query string, results []Result) error {
	path := c.entryPath(scope, query)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(c.Dir, 0o700); err != nil {
		return err
	}

	stored := slices.Clone(results)
	if stored == nil {
		stored = []Result{}
	}
	entry := cacheEntry{
		Query:     NormalizeQuery(query),
		Scope:     cleanScope(scope),
		Catalogue: scope.Catalogue,
		CachedAt:  c.now(),
		Results:   stored,
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return err
	}

	return writeFileAtomic(path, data)
}

// Delete removes the cached entry for scope and query, if present.
func (c *Cache) Delete(scope CacheScope, query string) error {
	path := c.entryPath(scope, query)
	if path == "" {
		return nil
	}
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

// Invalidate removes all cached search entries in c.Dir.
func (c *Cache) Invalidate() error {
	if c == nil || c.Dir == "" {
		return nil
	}
	entries, err := os.ReadDir(c.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		if strings.HasSuffix(name, ".json") {
			if err := os.Remove(filepath.Join(c.Dir, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	return nil
}

func writeFileAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".search-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpName, 0o600)
	if err := os.Rename(tmpName, dest); err != nil {
		// On Windows, replacing an existing file can fail if the target is
		// transiently locked; remove and retry once before failing.
		if removeErr := os.Remove(dest); removeErr == nil || errors.Is(removeErr, os.ErrNotExist) {
			if retryErr := os.Rename(tmpName, dest); retryErr == nil {
				cleanup = false
				return nil
			} else {
				return retryErr
			}
		}
		return err
	}
	cleanup = false
	return nil
}

// FormatAge formats a cached result's age for stderr status reporting
// (for example, "3 minutes ago").
func FormatAge(age time.Duration) string {
	if age < time.Minute {
		return "less than a minute ago"
	}
	minutes := int(age / time.Minute)
	if minutes == 1 {
		return "1 minute ago"
	}
	return fmt.Sprintf("%d minutes ago", minutes)
}
