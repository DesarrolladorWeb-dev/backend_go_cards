package httpapi

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

const sessionTTL = 30 * 24 * time.Hour

var (
	emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)
	// Hash de relleno para igualar tiempos cuando el correo no existe.
	dummyPasswordHash, _ = bcrypt.GenerateFromPassword(
		[]byte("lingocards-dummy-password"), bcrypt.DefaultCost,
	)
)

type contextKey int

const userContextKey contextKey = iota

// User es el usuario público que devuelve la API (nunca incluye el hash).
type User struct {
	ID        string    `json:"id"`
	Email     string    `json:"email"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"createdAt"`
}

type authResponse struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expiresAt"`
	User      User      `json:"user"`
}

type registerRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
	Name     string `json:"name"`
}

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func normalizeEmail(raw string) string {
	return strings.ToLower(strings.TrimSpace(raw))
}

func validateEmail(email string) string {
	if email == "" {
		return "El correo es obligatorio."
	}
	if len(email) > 254 || !emailPattern.MatchString(email) {
		return "El correo no es válido."
	}
	return ""
}

func validatePassword(password string) string {
	bytes := len([]byte(password))
	if bytes < 8 {
		return "La contraseña debe tener al menos 8 caracteres."
	}
	if bytes > 72 {
		return "La contraseña no puede superar los 72 caracteres."
	}
	return ""
}

func (s *Server) handleRegister(w http.ResponseWriter, r *http.Request) {
	var req registerRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	email := normalizeEmail(req.Email)
	if msg := validateEmail(email); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if msg := validatePassword(req.Password); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	name := strings.TrimSpace(req.Name)
	if utf8.RuneCountInString(name) > 80 {
		writeError(w, http.StatusBadRequest, "El nombre no puede superar los 80 caracteres.")
		return
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(req.Password), bcrypt.DefaultCost)
	if err != nil {
		log.Printf("hash de contraseña: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	ctx := r.Context()
	var user User
	err = s.pool.QueryRow(ctx, `
		INSERT INTO users (email, name, password_hash)
		VALUES ($1, $2, $3)
		RETURNING id::text, email, name, created_at
	`, email, name, string(hash)).Scan(&user.ID, &user.Email, &user.Name, &user.CreatedAt)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusConflict, "Ya existe una cuenta con ese correo.")
			return
		}
		log.Printf("registrar usuario: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	token, expiresAt, err := s.createSession(ctx, user.ID)
	if err != nil {
		log.Printf("crear sesión en registro: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	writeJSON(w, http.StatusCreated, authResponse{
		Token:     token,
		ExpiresAt: expiresAt,
		User:      user,
	})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req loginRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	email := normalizeEmail(req.Email)
	if email == "" || req.Password == "" {
		writeError(w, http.StatusBadRequest, "El correo y la contraseña son obligatorios.")
		return
	}

	ctx := r.Context()
	var user User
	var passwordHash string
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, email, name, password_hash, created_at
		FROM users
		WHERE email = $1
	`, email).Scan(&user.ID, &user.Email, &user.Name, &passwordHash, &user.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		_ = bcrypt.CompareHashAndPassword(dummyPasswordHash, []byte(req.Password))
		writeError(w, http.StatusUnauthorized, "Correo o contraseña incorrectos.")
		return
	}
	if err != nil {
		log.Printf("buscar usuario para login: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	if bcrypt.CompareHashAndPassword([]byte(passwordHash), []byte(req.Password)) != nil {
		writeError(w, http.StatusUnauthorized, "Correo o contraseña incorrectos.")
		return
	}

	token, expiresAt, err := s.createSession(ctx, user.ID)
	if err != nil {
		log.Printf("crear sesión en login: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	writeJSON(w, http.StatusOK, authResponse{
		Token:     token,
		ExpiresAt: expiresAt,
		User:      user,
	})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	if user == nil {
		writeError(w, http.StatusUnauthorized, "No autorizado.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"user": user})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	token := bearerToken(r)
	if token != "" {
		if _, err := s.pool.Exec(r.Context(),
			"DELETE FROM sessions WHERE token_hash = $1", hashToken(token),
		); err != nil {
			log.Printf("cerrar sesión: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) createSession(ctx context.Context, userID string) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	expiresAt := time.Now().UTC().Add(sessionTTL)

	_, err := s.pool.Exec(ctx, `
		INSERT INTO sessions (token_hash, user_id, expires_at)
		VALUES ($1, $2::text::uuid, $3)
	`, hashToken(token), userID, expiresAt)
	if err != nil {
		return "", time.Time{}, err
	}
	return token, expiresAt, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func bearerToken(r *http.Request) string {
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if header == "" {
		return ""
	}
	parts := strings.Fields(header)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return parts[1]
}

func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := bearerToken(r)
		if token == "" {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "No autorizado.")
			return
		}

		var user User
		err := s.pool.QueryRow(r.Context(), `
			SELECT u.id::text, u.email, u.name, u.created_at
			FROM sessions s
			JOIN users u ON u.id = s.user_id
			WHERE s.token_hash = $1 AND s.expires_at > now()
		`, hashToken(token)).Scan(&user.ID, &user.Email, &user.Name, &user.CreatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "Sesión inválida o expirada.")
			return
		}
		if err != nil {
			log.Printf("validar sesión: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}

		ctx := context.WithValue(r.Context(), userContextKey, &user)
		next(w, r.WithContext(ctx))
	}
}

func userFromContext(ctx context.Context) *User {
	user, _ := ctx.Value(userContextKey).(*User)
	return user
}
