package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/content"
	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/database"
	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/httpapi"
)

// TestAPIIntegration requiere una base PostgreSQL/Neon real:
//
//	TEST_DATABASE_URL='postgresql://...' go test ./...
func TestAPIIntegration(t *testing.T) {
	dsn := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL no está definido; se omite la prueba de integración")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pool, err := database.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("abrir base de datos: %v", err)
	}
	defer pool.Close()

	if err := database.Migrate(ctx, pool); err != nil {
		t.Fatalf("migrar: %v", err)
	}
	cards, err := content.Seed(ctx, pool)
	if err != nil {
		t.Fatalf("cargar contenido: %v", err)
	}
	if cards == 0 {
		t.Fatalf("no se cargaron tarjetas de contenido")
	}

	server := httptest.NewServer(httpapi.New(pool))
	defer server.Close()
	client := server.Client()

	email := fmt.Sprintf("mvp-test-%d@example.com", time.Now().UnixNano())
	cleanup := func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cleanupCancel()
		if _, err := pool.Exec(cleanupCtx, "DELETE FROM users WHERE email = $1", email); err != nil {
			t.Logf("limpieza de usuario de prueba: %v", err)
		}
	}
	defer cleanup()

	// Salud
	status, body := doJSON(t, client, http.MethodGet, server.URL+"/health", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /health = %d: %s", status, body)
	}

	// Mazos públicos
	status, body = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/decks", "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /decks = %d: %s", status, body)
	}
	var decksResp struct {
		Version int `json:"version"`
		Decks   []struct {
			ID        string `json:"id"`
			CardCount int    `json:"cardCount"`
			Cards     []struct {
				ID string `json:"id"`
			} `json:"cards"`
		} `json:"decks"`
	}
	if err := json.Unmarshal(body, &decksResp); err != nil {
		t.Fatalf("decodificar mazos: %v", err)
	}
	if decksResp.Version != 1 || len(decksResp.Decks) == 0 {
		t.Fatalf("respuesta de mazos inesperada: %s", body)
	}
	firstDeck := decksResp.Decks[0]
	if firstDeck.CardCount == 0 || len(firstDeck.Cards) != firstDeck.CardCount {
		t.Fatalf("el mazo %s tiene cardCount=%d y %d cartas", firstDeck.ID, firstDeck.CardCount, len(firstDeck.Cards))
	}
	cardID := firstDeck.Cards[0].ID
	secondCardID := firstDeck.Cards[1].ID

	status, body = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/decks/"+firstDeck.ID, "", nil)
	if status != http.StatusOK {
		t.Fatalf("GET /decks/%s = %d: %s", firstDeck.ID, status, body)
	}
	status, _ = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/decks/no-existe", "", nil)
	if status != http.StatusNotFound {
		t.Fatalf("mazo inexistente = %d, quiero 404", status)
	}

	// Registro
	registerPayload := map[string]interface{}{
		"email":    "  " + strings.ToUpper(email) + " ",
		"password": "Password123",
		"name":     "Usuario Prueba",
	}
	status, body = doJSON(t, client, http.MethodPost, server.URL+"/api/v1/auth/register", "", registerPayload)
	if status != http.StatusCreated {
		t.Fatalf("POST /auth/register = %d: %s", status, body)
	}
	var authResp struct {
		Token string `json:"token"`
		User  struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &authResp); err != nil {
		t.Fatalf("decodificar registro: %v", err)
	}
	if authResp.Token == "" || authResp.User.Email != email {
		t.Fatalf("registro inesperado: %s", body)
	}
	token := authResp.Token
	authHeader := "Bearer " + token

	// Correo duplicado
	status, body = doJSON(t, client, http.MethodPost, server.URL+"/api/v1/auth/register", "", registerPayload)
	if status != http.StatusConflict {
		t.Fatalf("registro duplicado = %d: %s", status, body)
	}

	// Perfil sin y con token
	status, _ = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/auth/me", "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("GET /auth/me sin token = %d, quiero 401", status)
	}
	status, body = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/auth/me", authHeader, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /auth/me = %d: %s", status, body)
	}

	// Login incorrecto y correcto
	status, _ = doJSON(t, client, http.MethodPost, server.URL+"/api/v1/auth/login", "", map[string]string{
		"email": email, "password": "incorrecta",
	})
	if status != http.StatusUnauthorized {
		t.Fatalf("login incorrecto = %d, quiero 401", status)
	}
	status, body = doJSON(t, client, http.MethodPost, server.URL+"/api/v1/auth/login", "", map[string]string{
		"email": email, "password": "Password123",
	})
	if status != http.StatusOK {
		t.Fatalf("login = %d: %s", status, body)
	}
	var loginResp struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(body, &loginResp); err != nil || loginResp.Token == "" {
		t.Fatalf("login sin token: %s (%v)", body, err)
	}

	// Progreso inválido (tarjeta desconocida)
	badProgress := map[string]interface{}{
		"progress": []map[string]interface{}{{
			"cardId":       "no-existe",
			"ease":         2.5,
			"intervalDays": 1,
			"reps":         1,
			"lapses":       0,
			"lastQuality":  4,
			"due":          "2026-12-24T10:00:00.000",
		}},
		"logs":            []interface{}{},
		"disabledCardIds": []string{},
	}
	status, body = doJSON(t, client, http.MethodPut, server.URL+"/api/v1/progress", authHeader, badProgress)
	if status != http.StatusBadRequest {
		t.Fatalf("progreso con tarjeta desconocida = %d: %s", status, body)
	}

	// Subir progreso con fechas estilo Dart (sin zona horaria)
	putPayload := map[string]interface{}{
		"progress": []map[string]interface{}{{
			"cardId":       cardID,
			"ease":         2.5,
			"intervalDays": 3,
			"reps":         2,
			"lapses":       1,
			"lastQuality":  4,
			"due":          "2026-12-24T10:00:00.000",
			"lastReviewed": "2026-12-21T09:30:00.000",
		}},
		"logs": []map[string]interface{}{{
			"cardId":        cardID,
			"quality":       4,
			"reviewedAt":    "2026-12-21T09:30:00.000",
			"intervalAfter": 3,
		}},
		"disabledCardIds": []string{secondCardID, secondCardID},
	}
	status, body = doJSON(t, client, http.MethodPut, server.URL+"/api/v1/progress", authHeader, putPayload)
	if status != http.StatusOK {
		t.Fatalf("PUT /progress = %d: %s", status, body)
	}

	// Descargar progreso
	status, body = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/progress", authHeader, nil)
	if status != http.StatusOK {
		t.Fatalf("GET /progress = %d: %s", status, body)
	}
	var progressResp struct {
		App      string `json:"app"`
		Version  int    `json:"version"`
		Progress []struct {
			CardID       string  `json:"cardId"`
			Ease         float64 `json:"ease"`
			IntervalDays int     `json:"intervalDays"`
			Reps         int     `json:"reps"`
			Lapses       int     `json:"lapses"`
			LastQuality  int     `json:"lastQuality"`
			Due          string  `json:"due"`
			LastReviewed string  `json:"lastReviewed"`
		} `json:"progress"`
		Logs []struct {
			CardID        string `json:"cardId"`
			Quality       int    `json:"quality"`
			ReviewedAt    string `json:"reviewedAt"`
			IntervalAfter int    `json:"intervalAfter"`
		} `json:"logs"`
		DisabledCardIDs []string `json:"disabledCardIds"`
	}
	if err := json.Unmarshal(body, &progressResp); err != nil {
		t.Fatalf("decodificar progreso: %v", err)
	}
	if progressResp.App != "lingo_cards" || progressResp.Version != 1 {
		t.Fatalf("cabecera de progreso inesperada: %s", body)
	}
	if len(progressResp.Progress) != 1 || len(progressResp.Logs) != 1 || len(progressResp.DisabledCardIDs) != 1 {
		t.Fatalf("conteos de progreso inesperados: %s", body)
	}
	entry := progressResp.Progress[0]
	if entry.CardID != cardID || entry.IntervalDays != 3 || entry.Reps != 2 || entry.Lapses != 1 || entry.LastQuality != 4 {
		t.Fatalf("progreso inesperado: %+v", entry)
	}
	if entry.Due != "2026-12-24T10:00:00Z" || entry.LastReviewed != "2026-12-21T09:30:00Z" {
		t.Fatalf("fechas inesperadas: due=%s lastReviewed=%s", entry.Due, entry.LastReviewed)
	}
	if progressResp.DisabledCardIDs[0] != secondCardID {
		t.Fatalf("desactivada inesperada: %v", progressResp.DisabledCardIDs)
	}

	// Reemplazar con estado vacío y luego borrar
	emptyPayload := map[string]interface{}{
		"progress":        []interface{}{},
		"logs":            []interface{}{},
		"disabledCardIds": []string{},
	}
	status, body = doJSON(t, client, http.MethodPut, server.URL+"/api/v1/progress", authHeader, emptyPayload)
	if status != http.StatusOK {
		t.Fatalf("PUT /progress vacío = %d: %s", status, body)
	}
	status, body = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/progress", authHeader, nil)
	if status != http.StatusOK || !strings.Contains(string(body), `"progress":[]`) {
		t.Fatalf("progreso vacío inesperado: %d %s", status, body)
	}
	status, _ = doJSON(t, client, http.MethodDelete, server.URL+"/api/v1/progress", authHeader, nil)
	if status != http.StatusNoContent {
		t.Fatalf("DELETE /progress = %d, quiero 204", status)
	}

	// Logout invalida el token
	status, _ = doJSON(t, client, http.MethodPost, server.URL+"/api/v1/auth/logout", authHeader, nil)
	if status != http.StatusNoContent {
		t.Fatalf("POST /auth/logout = %d, quiero 204", status)
	}
	status, _ = doJSON(t, client, http.MethodGet, server.URL+"/api/v1/auth/me", authHeader, nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("GET /auth/me tras logout = %d, quiero 401", status)
	}
}

func doJSON(t *testing.T, client *http.Client, method, url, auth string, payload interface{}) (int, []byte) {
	t.Helper()
	var reader io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			t.Fatalf("marshal payload: %v", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, url, reader)
	if err != nil {
		t.Fatalf("crear request: %v", err)
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("leer respuesta: %v", err)
	}
	return resp.StatusCode, body
}
