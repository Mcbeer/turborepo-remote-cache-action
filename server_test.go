package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type fakeStore struct {
	mu   sync.Mutex
	data map[string][]byte
	meta map[string]Meta
}

func newFake() *fakeStore {
	return &fakeStore{data: map[string][]byte{}, meta: map[string]Meta{}}
}

func (f *fakeStore) Get(_ context.Context, key string) (io.ReadCloser, Meta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	b, ok := f.data[key]
	if !ok {
		return nil, Meta{}, ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), f.meta[key], nil
}

func (f *fakeStore) Head(_ context.Context, key string) (Meta, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	m, ok := f.meta[key]
	if !ok {
		return Meta{}, ErrNotFound
	}
	return m, nil
}

func (f *fakeStore) Put(_ context.Context, key string, body io.Reader, meta Meta) error {
	b, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[key] = b
	f.meta[key] = meta
	return nil
}

const token = "secret"

func setup() (*fakeStore, http.Handler) {
	fs := newFake()
	return fs, (&Server{store: fs, token: token, prefix: "pfx"}).Handler()
}

func do(t *testing.T, h http.Handler, method, target string, body io.Reader, hdr map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, target, body)
	req.Header.Set("Authorization", "Bearer "+token)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHealthNoAuth(t *testing.T) {
	_, h := setup()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("health = %d", rec.Code)
	}
}

func TestAuth(t *testing.T) {
	_, h := setup()
	for _, auth := range []string{"", "Bearer wrong", token} {
		req := httptest.NewRequest(http.MethodGet, "/v8/artifacts/abc123?teamId=t", nil)
		if auth != "" {
			req.Header.Set("Authorization", auth)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("auth %q: code = %d, want 401", auth, rec.Code)
		}
	}
	rec := do(t, h, http.MethodGet, "/v8/artifacts/status", nil, nil)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled"`) {
		t.Fatalf("status = %d %s", rec.Code, rec.Body)
	}
}

func TestPutGetHead(t *testing.T) {
	fs, h := setup()
	rec := do(t, h, http.MethodPut, "/v8/artifacts/abc123?teamId=team1", strings.NewReader("payload"),
		map[string]string{"x-artifact-duration": "42", "x-artifact-tag": "tagv"})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("put = %d %s", rec.Code, rec.Body)
	}
	if _, ok := fs.data["pfx/team1/abc123"]; !ok {
		t.Fatalf("key not stored: %v", fs.data)
	}

	rec = do(t, h, http.MethodGet, "/v8/artifacts/abc123?teamId=team1", nil, nil)
	if rec.Code != http.StatusOK || rec.Body.String() != "payload" {
		t.Fatalf("get = %d %q", rec.Code, rec.Body)
	}
	if rec.Header().Get("x-artifact-duration") != "42" || rec.Header().Get("x-artifact-tag") != "tagv" {
		t.Fatalf("headers = %v", rec.Header())
	}

	rec = do(t, h, http.MethodHead, "/v8/artifacts/abc123?slug=team1", nil, nil)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Length") != "7" {
		t.Fatalf("head = %d %v", rec.Code, rec.Header())
	}
}

func TestNotFound(t *testing.T) {
	_, h := setup()
	for _, m := range []string{http.MethodGet, http.MethodHead} {
		if rec := do(t, h, m, "/v8/artifacts/missing?teamId=t", nil, nil); rec.Code != http.StatusNotFound {
			t.Errorf("%s = %d, want 404", m, rec.Code)
		}
	}
}

func TestTeamScoping(t *testing.T) {
	_, h := setup()
	do(t, h, http.MethodPut, "/v8/artifacts/abc?teamId=a", strings.NewReader("x"), nil)
	if rec := do(t, h, http.MethodGet, "/v8/artifacts/abc?teamId=b", nil, nil); rec.Code != http.StatusNotFound {
		t.Fatalf("other team get = %d, want 404", rec.Code)
	}
	if rec := do(t, h, http.MethodGet, "/v8/artifacts/abc", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("no team get = %d, want 400", rec.Code)
	}
}

func TestInvalidInput(t *testing.T) {
	fs, h := setup()
	for _, target := range []string{
		"/v8/artifacts/..%2F..%2Fetc?teamId=t",
		"/v8/artifacts/a.b?teamId=t",
		"/v8/artifacts/abc?teamId=..",
		"/v8/artifacts/abc?teamId=a%2Fb",
	} {
		if rec := do(t, h, http.MethodPut, target, strings.NewReader("x"), nil); rec.Code != http.StatusBadRequest {
			t.Errorf("put %s = %d, want 400", target, rec.Code)
		}
	}
	if len(fs.data) != 0 {
		t.Fatalf("stored on invalid input: %v", fs.data)
	}
}

func TestBatchQuery(t *testing.T) {
	_, h := setup()
	do(t, h, http.MethodPut, "/v8/artifacts/aaa?teamId=t", strings.NewReader("12345"),
		map[string]string{"x-artifact-duration": "9", "x-artifact-tag": "g"})
	rec := do(t, h, http.MethodPost, "/v8/artifacts?teamId=t", strings.NewReader(`{"hashes":["aaa","bbb"]}`), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("query = %d %s", rec.Code, rec.Body)
	}
	var got map[string]*artifactInfo
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if a := got["aaa"]; a == nil || a.Size != 5 || a.TaskDurationMs != 9 || a.Tag != "g" {
		t.Fatalf("aaa = %+v", a)
	}
	if b, ok := got["bbb"]; !ok || b != nil {
		t.Fatalf("bbb = %+v present=%v", b, ok)
	}
	rec = do(t, h, http.MethodPost, "/v8/artifacts?teamId=t", strings.NewReader(`{"hashes":["../x"]}`), nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid query hash = %d", rec.Code)
	}
}

func TestEvents(t *testing.T) {
	_, h := setup()
	if rec := do(t, h, http.MethodPost, "/v8/artifacts/events?teamId=t", strings.NewReader(`[]`), nil); rec.Code != http.StatusOK {
		t.Fatalf("events = %d", rec.Code)
	}
}
