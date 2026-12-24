package httpapi

import (
	"context"
	"log"
	"net/http"
	"os"
	"runtime/debug"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Server agrupa las dependencias de la API HTTP.
type Server struct {
	pool       *pgxpool.Pool
	corsOrigin string
}

// New construye el handler HTTP con todas las rutas y middlewares.
func New(pool *pgxpool.Pool) http.Handler {
	corsOrigin := strings.TrimSpace(os.Getenv("CORS_ORIGIN"))
	if corsOrigin == "" {
		corsOrigin = "*"
	}
	s := &Server{pool: pool, corsOrigin: corsOrigin}

	mux := http.NewServeMux()
	mux.HandleFunc("/", s.allow(http.MethodGet, s.handleRoot))
	mux.HandleFunc("/health", s.allow(http.MethodGet, s.handleHealth))

	mux.HandleFunc("/api/v1/auth/register", s.allow(http.MethodPost, s.handleRegister))
	mux.HandleFunc("/api/v1/auth/login", s.allow(http.MethodPost, s.handleLogin))
	mux.HandleFunc("/api/v1/auth/me", s.allow(http.MethodGet, s.requireAuth(s.handleMe)))
	mux.HandleFunc("/api/v1/auth/logout", s.allow(http.MethodPost, s.requireAuth(s.handleLogout)))

	mux.HandleFunc("/api/v1/decks", s.allow(http.MethodGet, s.handleListDecks))
	mux.HandleFunc("/api/v1/decks/", s.allow(http.MethodGet, s.handleGetDeck))

	mux.HandleFunc("/api/v1/progress", s.requireAuth(s.handleProgress))

	var h http.Handler = mux
	h = s.withCORS(h)
	h = s.withLogging(h)
	h = s.withRecovery(h)
	return h
}

func (s *Server) allow(method string, next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Render puede sondear la salud con HEAD; se atiende como GET.
		isHeadOfGet := method == http.MethodGet && r.Method == http.MethodHead
		if r.Method != method && !isHeadOfGet {
			w.Header().Set("Allow", method)
			if method == http.MethodGet {
				w.Header().Set("Allow", "GET, HEAD")
			}
			writeError(w, http.StatusMethodNotAllowed, "Método no permitido.")
			return
		}
		next(w, r)
	}
}

func (s *Server) handleRoot(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/" {
		writeError(w, http.StatusNotFound, "Ruta no encontrada.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"name":    "lingo-cards-api",
		"version": "1.0.0",
		"status":  "ok",
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if err := s.pool.Ping(ctx); err != nil {
		log.Printf("health check: %v", err)
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{
			"status":   "error",
			"database": "unavailable",
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"status":   "ok",
		"database": "ok",
	})
}

func (s *Server) withCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Access-Control-Allow-Origin", s.corsOrigin)
		w.Header().Set("Vary", "Origin")
		if r.Method == http.MethodOptions {
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

func (r *statusRecorder) Write(b []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.ResponseWriter.Write(b)
}

func (s *Server) withLogging(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w}
		next.ServeHTTP(rec, r)
		status := rec.status
		if status == 0 {
			status = http.StatusOK
		}
		log.Printf("%s %s -> %d (%s)", r.Method, r.URL.Path, status,
			time.Since(start).Round(time.Millisecond))
	})
}

func (s *Server) withRecovery(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				log.Printf("pánico en %s %s: %v\n%s", r.Method, r.URL.Path, rec, debug.Stack())
				writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			}
		}()
		next.ServeHTTP(w, r)
	})
}
