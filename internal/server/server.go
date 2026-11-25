// Package server implements the local HTTP API (SPEC §9/§11.3).
package server

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/affer-dev/affer/internal/paths"
	"github.com/affer-dev/affer/internal/schema"
	"github.com/affer-dev/affer/internal/store"
)

// AgentRunner is the agent seam tests and the CLI inject.
type AgentRunner interface {
	RunSession(ctx context.Context, sessionID, prompt string) (<-chan schema.AgentEvent, error)
}

// RealAgent adapts *agent.Agent (whose RunSession takes attachments).
type RealAgent struct {
	A AgentLike
}

// AgentLike is the subset of *agent.Agent the server needs.
type AgentLike interface {
	RunSession(ctx context.Context, sessionID, prompt string, attachments []schema.AttachmentData) (<-chan schema.AgentEvent, error)
}

// RunSession implements AgentRunner.
func (r RealAgent) RunSession(ctx context.Context, sessionID, prompt string) (<-chan schema.AgentEvent, error) {
	return r.A.RunSession(ctx, sessionID, prompt, nil)
}

// ServerDeps wires the server's collaborators.
type ServerDeps struct {
	// Runner executes one prompt against a session.
	Runner AgentRunner
	// Store lists sessions and reads history; may be nil for tests.
	Store *store.Store
	// ProjectDir restricts visible sessions; sessions owned by other
	// directories are rejected with 403.
	ProjectDir string
	// TokenPath overrides the bearer-token file (tests); empty uses the
	// standard global config dir location.
	TokenPath string
}

// Server is the local HTTP API.
type Server struct {
	deps    ServerDeps
	token   atomic.Value // string
	handler http.Handler
}

// NewServerDeps constructs deps (used by the CLI).
func NewServerDeps(runner AgentRunner, st *store.Store, projectDir, tokenPath string) ServerDeps {
	return ServerDeps{Runner: runner, Store: st, ProjectDir: projectDir, TokenPath: tokenPath}
}

// New builds a Server, generating the bearer token if missing.
func New(deps ServerDeps) *Server {
	s := &Server{deps: deps}
	s.token.Store("")
	s.handler = s.routes()
	return s
}

// TokenPath resolves the token file location.
func (s *Server) TokenPath() string {
	if s.deps.TokenPath != "" {
		return s.deps.TokenPath
	}
	return defaultTokenPath()
}

// loadToken reads (or creates with 0600) the bearer token file.
func (s *Server) loadToken() (string, error) {
	path := s.TokenPath()
	data, err := os.ReadFile(path)
	if err == nil {
		tok := strings.TrimSpace(string(data))
		if tok != "" {
			s.token.Store(tok)
			return tok, nil
		}
	}
	tok, err := newToken()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(tok+"\n"), 0o600); err != nil {
		return "", err
	}
	s.token.Store(tok)
	return tok, nil
}

func newToken() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", s.handleHealth)
	mux.HandleFunc("/sessions", s.auth(s.handleSessions))
	mux.HandleFunc("/run", s.auth(s.handleRun))
	mux.HandleFunc("/sessions/", s.auth(s.handleSessionSub))
	return mux
}

// Handler returns the HTTP handler (for httptest).
func (s *Server) Handler() http.Handler { return s.handler }

func writeErr(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

// auth enforces the bearer token; missing/invalid = 401.
func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		tok, _ := s.token.Load().(string)
		if tok == "" {
			t, err := s.loadToken()
			if err != nil {
				writeErr(w, http.StatusInternalServerError, "token_unavailable")
				return
			}
			tok = t
		}
		got := bearerToken(r)
		if got == "" || subtle.ConstantTimeCompare([]byte(got), []byte(tok)) != 1 {
			writeErr(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next(w, r)
	}
}

func bearerToken(r *http.Request) string {
	h := r.Header.Get("Authorization")
	if !strings.HasPrefix(h, "Bearer ") {
		return ""
	}
	return strings.TrimSpace(strings.TrimPrefix(h, "Bearer "))
}

// handleHealth is unauthenticated.
func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "service": "affer-server", "version": "0.2.0"})
}

func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request) {
	if s.deps.Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "no_store")
		return
	}
	sessions, err := s.deps.Store.ListSessions(s.deps.ProjectDir, 100, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(sessions)
}

// handleSessionSub serves GET /sessions/{id} and /sessions/{id}/messages.
func (s *Server) handleSessionSub(w http.ResponseWriter, r *http.Request) {
	if s.deps.Store == nil {
		writeErr(w, http.StatusServiceUnavailable, "no_store")
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, "/sessions/")
	id := rest
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		id = rest[:i]
	}
	if id == "" {
		writeErr(w, http.StatusNotFound, "not_found")
		return
	}
	sess, err := s.deps.Store.GetSession(id)
	if err != nil {
		writeErr(w, http.StatusNotFound, "not_found")
		return
	}
	if sess.ProjectDir != s.deps.ProjectDir {
		writeErr(w, http.StatusForbidden, "forbidden")
		return
	}
	history, err := s.deps.Store.History(id, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"session": sess, "messages": history})
}

// handleRun streams NDJSON AgentEvent envelopes for POST /run.
func (s *Server) handleRun(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	var body struct {
		SessionID string `json:"session_id"`
		Prompt    string `json:"prompt"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid_json")
		return
	}
	if body.SessionID == "" || body.Prompt == "" {
		writeErr(w, http.StatusBadRequest, "session_id and prompt are required")
		return
	}
	// Session ownership check.
	if s.deps.Store != nil && body.SessionID != "" {
		if sess, err := s.deps.Store.GetSession(body.SessionID); err == nil && sess != nil {
			if sess.ProjectDir != s.deps.ProjectDir {
				writeErr(w, http.StatusForbidden, "forbidden")
				return
			}
		}
	}
	evs, err := s.deps.Runner.RunSession(r.Context(), body.SessionID, body.Prompt)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	enc := json.NewEncoder(w)
	for ev := range evs {
		if err := enc.Encode(ev); err != nil {
			return
		}
		fl.Flush()
	}
}

// Serve runs the server on 127.0.0.1:port until SIGTERM/SIGINT.
func (s *Server) Serve(port int) error {
	if _, err := s.loadToken(); err != nil {
		return fmt.Errorf("server: token: %w", err)
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	srv := &http.Server{Addr: addr, Handler: s.handler, ReadHeaderTimeout: 10 * time.Second}
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.ListenAndServe()
	}()
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, os.Interrupt, syscall.SIGINT)
	select {
	case err := <-errCh:
		return err
	case <-sig:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return nil
}

func defaultTokenPath() string { return paths.ServerTokenPath() }
