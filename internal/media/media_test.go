package media

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStageServeAndRevoke(t *testing.T) {
	dir := t.TempDir()
	fpath := filepath.Join(dir, "clip.mp4")
	content := []byte("fake-mp4-bytes-1234567890")
	if err := os.WriteFile(fpath, content, 0o600); err != nil {
		t.Fatal(err)
	}

	st := NewStore()
	rel, tok, _, err := st.Stage(fpath, 5*time.Minute, 2)
	if err != nil {
		t.Fatalf("Stage: %v", err)
	}
	if !strings.HasPrefix(rel, "/media/") || !strings.HasSuffix(rel, ".mp4") {
		t.Fatalf("unexpected relPath: %q", rel)
	}

	h := st.HTTPHandler()

	// Fetch 1 succeeds.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, rel, nil)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != string(content) {
		t.Fatalf("fetch 1 failed: code=%d body=%q", rec.Code, rec.Body.String())
	}

	// Fetch 2 succeeds and exhausts maxFetches=2.
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, rel, nil))
	if rec2.Code != http.StatusOK {
		t.Fatalf("fetch 2 failed: code=%d", rec2.Code)
	}

	// Fetch 3 returns 404 (auto-revoked).
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, httptest.NewRequest(http.MethodGet, rel, nil))
	if rec3.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after maxFetches, got %d", rec3.Code)
	}

	// Explicit revoke works too.
	rel2, tok2, _, err := st.Stage(fpath, 5*time.Minute, 10)
	if err != nil {
		t.Fatal(err)
	}
	st.Revoke(tok2)
	_ = tok
	rec4 := httptest.NewRecorder()
	h.ServeHTTP(rec4, httptest.NewRequest(http.MethodGet, rel2, nil))
	if rec4.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after Revoke, got %d", rec4.Code)
	}
}
