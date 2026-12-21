package media

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Entry represents a temporarily staged local media file accessible via a random token URL.
type Entry struct {
	Token     string
	FilePath  string
	Ext       string
	ExpiresAt time.Time
	Remaining int // remaining GET/HEAD requests allowed before expiry (0 = unlimited until TTL)
}

// Store holds ephemeral, token-gated local media files served over the active HTTPS tunnel
// (used e.g. by Meta/Instagram Graph API which requires a public HTTPS URL to pull Reels).
type Store struct {
	mu      sync.Mutex
	entries map[string]*Entry
}

var defaultStore = NewStore()

// Default returns the process-wide ephemeral media store.
func Default() *Store {
	return defaultStore
}

// NewStore creates an empty ephemeral media store.
func NewStore() *Store {
	return &Store{entries: make(map[string]*Entry)}
}

// Stage registers a local file under a cryptographically random token for ttl duration.
// Returns the relative URL path (e.g. "/media/<token>.mp4") and token.
func (s *Store) Stage(filePath string, ttl time.Duration, maxFetches int) (relPath string, token string, expiresAt time.Time, err error) {
	abs, err := filepath.Abs(filePath)
	if err != nil {
		return "", "", time.Time{}, err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", "", time.Time{}, err
	}
	if info.IsDir() {
		return "", "", time.Time{}, errors.New("cannot stage a directory")
	}
	if ttl <= 0 {
		ttl = 15 * time.Minute
	}
	if ttl > 60*time.Minute {
		ttl = 60 * time.Minute
	}

	var buf [24]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", "", time.Time{}, err
	}
	tok := hex.EncodeToString(buf[:])
	ext := strings.ToLower(filepath.Ext(abs))
	if len(ext) > 10 {
		ext = ""
	}
	exp := time.Now().Add(ttl)

	s.mu.Lock()
	s.pruneLocked(time.Now())
	s.entries[tok] = &Entry{
		Token:     tok,
		FilePath:  abs,
		Ext:       ext,
		ExpiresAt: exp,
		Remaining: maxFetches,
	}
	s.mu.Unlock()

	return fmt.Sprintf("/media/%s%s", tok, ext), tok, exp, nil
}

// Revoke immediately invalidates a staged token.
func (s *Store) Revoke(token string) {
	s.mu.Lock()
	delete(s.entries, token)
	s.mu.Unlock()
}

func (s *Store) pruneLocked(now time.Time) {
	for k, e := range s.entries {
		if now.After(e.ExpiresAt) {
			delete(s.entries, k)
		}
	}
}

// HTTPHandler serves GET/HEAD requests for /media/<token>[.<ext>] with Range support.
func (s *Store) HTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		name := strings.TrimPrefix(r.URL.Path, "/media/")
		if name == "" || strings.ContainsAny(name, `/\`) {
			http.NotFound(w, r)
			return
		}
		tok := name
		if dot := strings.IndexByte(name, '.'); dot > 0 {
			tok = name[:dot]
		}

		now := time.Now()
		s.mu.Lock()
		s.pruneLocked(now)
		entry, ok := s.entries[tok]
		if !ok || now.After(entry.ExpiresAt) {
			delete(s.entries, tok)
			s.mu.Unlock()
			http.NotFound(w, r)
			return
		}
		filePath := entry.FilePath
		ext := entry.Ext
		if entry.Remaining > 0 && r.Method == http.MethodGet {
			entry.Remaining--
			if entry.Remaining <= 0 {
				delete(s.entries, tok)
			}
		}
		s.mu.Unlock()

		if ct := mime.TypeByExtension(ext); ct != "" {
			w.Header().Set("Content-Type", ct)
		} else if ext == ".mp4" {
			w.Header().Set("Content-Type", "video/mp4")
		}
		w.Header().Set("Cache-Control", "no-store")
		http.ServeFile(w, r, filePath)
	})
}
