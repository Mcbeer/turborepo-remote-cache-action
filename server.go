package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"regexp"
	"strconv"
)

var (
	hashRe = regexp.MustCompile(`^[A-Za-z0-9]{1,128}$`)
	teamRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
)

// Server serves the Turborepo remote cache API v8.
type Server struct {
	store  Store
	token  string
	prefix string
}

// Handler returns the HTTP routes.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	mux.HandleFunc("GET /v8/artifacts/status", s.auth(s.status))
	mux.HandleFunc("POST /v8/artifacts/events", s.auth(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	mux.HandleFunc("POST /v8/artifacts", s.auth(s.query))
	mux.HandleFunc("PUT /v8/artifacts/{hash}", s.auth(s.put))
	// GET patterns also match HEAD; get dispatches HEAD to head.
	mux.HandleFunc("GET /v8/artifacts/{hash}", s.auth(s.get))
	return mux
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	want := []byte("Bearer " + s.token)
	return func(w http.ResponseWriter, r *http.Request) {
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), want) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

// key builds <prefix>/<team>/<hash> after validating both parts.
func (s *Server) key(r *http.Request, hash string) (string, bool) {
	team := r.URL.Query().Get("teamId")
	if team == "" {
		team = r.URL.Query().Get("slug")
	}
	if !teamRe.MatchString(team) || !hashRe.MatchString(hash) {
		return "", false
	}
	k := team + "/" + hash
	if s.prefix != "" {
		k = s.prefix + "/" + k
	}
	return k, true
}

func (s *Server) status(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "enabled"})
}

func (s *Server) put(w http.ResponseWriter, r *http.Request) {
	key, ok := s.key(r, r.PathValue("hash"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid hash or team")
		return
	}
	if r.ContentLength < 0 {
		writeError(w, http.StatusLengthRequired, "content-length required")
		return
	}
	meta := Meta{
		Size:     r.ContentLength,
		Duration: r.Header.Get("x-artifact-duration"),
		Tag:      r.Header.Get("x-artifact-tag"),
	}
	if err := s.store.Put(r.Context(), key, r.Body, meta); err != nil {
		log.Printf("put %s: %v", key, err)
		writeError(w, http.StatusInternalServerError, "store error")
		return
	}
	writeJSON(w, http.StatusAccepted, map[string][]string{"urls": {r.URL.Path}})
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead {
		s.head(w, r)
		return
	}
	key, ok := s.key(r, r.PathValue("hash"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid hash or team")
		return
	}
	body, meta, err := s.store.Get(r.Context(), key)
	if !s.storeOK(w, key, err) {
		return
	}
	defer body.Close()
	setMetaHeaders(w, meta)
	w.Header().Set("Content-Type", "application/octet-stream")
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, body); err != nil {
		log.Printf("get %s: %v", key, err)
	}
}

func (s *Server) head(w http.ResponseWriter, r *http.Request) {
	key, ok := s.key(r, r.PathValue("hash"))
	if !ok {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	meta, err := s.store.Head(r.Context(), key)
	if !s.storeOK(w, key, err) {
		return
	}
	setMetaHeaders(w, meta)
	w.WriteHeader(http.StatusOK)
}

type artifactInfo struct {
	Size           int64  `json:"size"`
	TaskDurationMs int64  `json:"taskDurationMs"`
	Tag            string `json:"tag,omitempty"`
}

// query answers POST /v8/artifacts with info per hash; missing hashes map to null.
func (s *Server) query(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Hashes []string `json:"hashes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid body")
		return
	}
	out := make(map[string]*artifactInfo, len(req.Hashes))
	for _, h := range req.Hashes {
		key, ok := s.key(r, h)
		if !ok {
			writeError(w, http.StatusBadRequest, "invalid hash or team")
			return
		}
		meta, err := s.store.Head(r.Context(), key)
		if errors.Is(err, ErrNotFound) {
			out[h] = nil
			continue
		}
		if err != nil {
			log.Printf("query %s: %v", key, err)
			writeError(w, http.StatusInternalServerError, "store error")
			return
		}
		d, _ := strconv.ParseInt(meta.Duration, 10, 64)
		out[h] = &artifactInfo{Size: meta.Size, TaskDurationMs: d, Tag: meta.Tag}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) storeOK(w http.ResponseWriter, key string, err error) bool {
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrNotFound):
		writeError(w, http.StatusNotFound, "not found")
	default:
		log.Printf("store %s: %v", key, err)
		writeError(w, http.StatusInternalServerError, "store error")
	}
	return false
}

func setMetaHeaders(w http.ResponseWriter, m Meta) {
	if m.Size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(m.Size, 10))
	}
	if m.Duration != "" {
		w.Header().Set("x-artifact-duration", m.Duration)
	}
	if m.Tag != "" {
		w.Header().Set("x-artifact-tag", m.Tag)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]map[string]string{"error": {"message": msg}})
}
