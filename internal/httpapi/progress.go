package httpapi

import (
	"context"
	"errors"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type progressItem struct {
	CardID       string    `json:"cardId"`
	Ease         float64   `json:"ease"`
	IntervalDays int       `json:"intervalDays"`
	Reps         int       `json:"reps"`
	Lapses       int       `json:"lapses"`
	LastQuality  int       `json:"lastQuality"`
	Due          FlexTime  `json:"due"`
	LastReviewed *FlexTime `json:"lastReviewed,omitempty"`
}

type logItem struct {
	CardID        string   `json:"cardId"`
	Quality       int      `json:"quality"`
	ReviewedAt    FlexTime `json:"reviewedAt"`
	IntervalAfter int      `json:"intervalAfter"`
}

type progressPayload struct {
	Progress        []progressItem `json:"progress"`
	Logs            []logItem      `json:"logs"`
	DisabledCardIDs []string       `json:"disabledCardIds"`
}

type validationError struct {
	status  int
	message string
}

func (e *validationError) Error() string { return e.message }

func (s *Server) handleProgress(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		s.handleGetProgress(w, r)
	case http.MethodPut:
		s.handlePutProgress(w, r)
	case http.MethodDelete:
		s.handleDeleteProgress(w, r)
	default:
		w.Header().Set("Allow", "GET, PUT, DELETE")
		writeError(w, http.StatusMethodNotAllowed, "Método no permitido.")
	}
}

func (s *Server) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	ctx := r.Context()

	progress := make([]progressItem, 0)
	rows, err := s.pool.Query(ctx, `
		SELECT card_id, ease, interval_days, reps, lapses, last_quality, due, last_reviewed
		FROM user_progress
		WHERE user_id = $1::text::uuid
		ORDER BY card_id
	`, user.ID)
	if err != nil {
		log.Printf("leer progreso: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	for rows.Next() {
		var item progressItem
		var due time.Time
		var lastReviewed *time.Time
		if err := rows.Scan(
			&item.CardID, &item.Ease, &item.IntervalDays, &item.Reps,
			&item.Lapses, &item.LastQuality, &due, &lastReviewed,
		); err != nil {
			rows.Close()
			log.Printf("leer progreso: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}
		item.Due = FlexTime{Time: due.UTC()}
		item.LastReviewed = flexTimePtr(lastReviewed)
		progress = append(progress, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		log.Printf("leer progreso: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	logs := make([]logItem, 0)
	logRows, err := s.pool.Query(ctx, `
		SELECT card_id, quality, reviewed_at, interval_after
		FROM review_logs
		WHERE user_id = $1::text::uuid
		ORDER BY reviewed_at, id
	`, user.ID)
	if err != nil {
		log.Printf("leer historial: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	for logRows.Next() {
		var item logItem
		var reviewedAt time.Time
		if err := logRows.Scan(
			&item.CardID, &item.Quality, &reviewedAt, &item.IntervalAfter,
		); err != nil {
			logRows.Close()
			log.Printf("leer historial: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}
		item.ReviewedAt = FlexTime{Time: reviewedAt.UTC()}
		logs = append(logs, item)
	}
	logRows.Close()
	if err := logRows.Err(); err != nil {
		log.Printf("leer historial: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	disabled := make([]string, 0)
	disabledRows, err := s.pool.Query(ctx, `
		SELECT card_id
		FROM user_disabled_cards
		WHERE user_id = $1::text::uuid
		ORDER BY card_id
	`, user.ID)
	if err != nil {
		log.Printf("leer tarjetas desactivadas: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	for disabledRows.Next() {
		var cardID string
		if err := disabledRows.Scan(&cardID); err != nil {
			disabledRows.Close()
			log.Printf("leer tarjetas desactivadas: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}
		disabled = append(disabled, cardID)
	}
	disabledRows.Close()
	if err := disabledRows.Err(); err != nil {
		log.Printf("leer tarjetas desactivadas: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	// Incluye los campos de ProgressBackup para que la app pueda restaurarlo.
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"app":             "lingo_cards",
		"version":         1,
		"exportedAt":      time.Now().UTC(),
		"progress":        progress,
		"logs":            logs,
		"disabledCardIds": disabled,
	})
}

func (s *Server) handlePutProgress(w http.ResponseWriter, r *http.Request) {
	var payload progressPayload
	if err := decodeJSON(w, r, &payload); err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, errPayloadTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeError(w, status, err.Error())
		return
	}
	if err := validateProgressPayload(&payload); err != nil {
		writeError(w, err.status, err.message)
		return
	}

	user := userFromContext(r.Context())
	saved, err := s.saveProgress(r.Context(), user.ID, &payload)
	if err != nil {
		var valErr *validationError
		if errors.As(err, &valErr) {
			writeError(w, valErr.status, valErr.message)
			return
		}
		log.Printf("guardar progreso: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{
		"saved": map[string]int{
			"progress":      saved.progress,
			"logs":          saved.logs,
			"disabledCards": saved.disabledCards,
		},
		"syncedAt": time.Now().UTC(),
	})
}

func (s *Server) handleDeleteProgress(w http.ResponseWriter, r *http.Request) {
	user := userFromContext(r.Context())
	ctx := r.Context()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		log.Printf("reiniciar progreso: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, query := range []string{
		"DELETE FROM user_progress WHERE user_id = $1::text::uuid",
		"DELETE FROM review_logs WHERE user_id = $1::text::uuid",
		"DELETE FROM user_disabled_cards WHERE user_id = $1::text::uuid",
	} {
		if _, err := tx.Exec(ctx, query, user.ID); err != nil {
			log.Printf("reiniciar progreso: %v", err)
			writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
			return
		}
	}
	if err := tx.Commit(ctx); err != nil {
		log.Printf("reiniciar progreso: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func validateProgressPayload(p *progressPayload) *validationError {
	if p.Progress == nil {
		p.Progress = []progressItem{}
	}
	if p.Logs == nil {
		p.Logs = []logItem{}
	}
	if p.DisabledCardIDs == nil {
		p.DisabledCardIDs = []string{}
	}
	if len(p.Progress) > 5000 {
		return &validationError{http.StatusBadRequest, "Demasiadas entradas de progreso."}
	}
	if len(p.Logs) > 100000 {
		return &validationError{http.StatusBadRequest, "Demasiadas entradas en el historial."}
	}
	if len(p.DisabledCardIDs) > 10000 {
		return &validationError{http.StatusBadRequest, "Demasiadas tarjetas desactivadas."}
	}

	seenProgress := make(map[string]struct{}, len(p.Progress))
	for i := range p.Progress {
		item := &p.Progress[i]
		if strings.TrimSpace(item.CardID) == "" {
			return &validationError{http.StatusBadRequest, "Hay una entrada de progreso sin cardId."}
		}
		if _, dup := seenProgress[item.CardID]; dup {
			return &validationError{
				http.StatusBadRequest,
				"Tarjeta duplicada en progreso: " + item.CardID,
			}
		}
		seenProgress[item.CardID] = struct{}{}
		if math.IsNaN(item.Ease) || math.IsInf(item.Ease, 0) || item.Ease <= 0 {
			return &validationError{http.StatusBadRequest, "ease inválido en " + item.CardID}
		}
		if item.IntervalDays < 0 || item.Reps < 0 || item.Lapses < 0 {
			return &validationError{http.StatusBadRequest, "Valores negativos en " + item.CardID}
		}
		if item.LastQuality < 0 || item.LastQuality > 5 {
			return &validationError{http.StatusBadRequest, "lastQuality debe estar entre 0 y 5."}
		}
		if item.Due.IsZero() {
			return &validationError{http.StatusBadRequest, "due es obligatorio en " + item.CardID}
		}
	}

	for i := range p.Logs {
		item := &p.Logs[i]
		if strings.TrimSpace(item.CardID) == "" {
			return &validationError{http.StatusBadRequest, "Hay un registro del historial sin cardId."}
		}
		if item.Quality < 0 || item.Quality > 5 {
			return &validationError{http.StatusBadRequest, "quality debe estar entre 0 y 5."}
		}
		if item.IntervalAfter < 0 {
			return &validationError{http.StatusBadRequest, "intervalAfter no puede ser negativo."}
		}
		if item.ReviewedAt.IsZero() {
			return &validationError{http.StatusBadRequest, "reviewedAt es obligatorio en el historial."}
		}
	}

	seenDisabled := make(map[string]struct{}, len(p.DisabledCardIDs))
	uniqueDisabled := make([]string, 0, len(p.DisabledCardIDs))
	for _, cardID := range p.DisabledCardIDs {
		if strings.TrimSpace(cardID) == "" {
			return &validationError{http.StatusBadRequest, "Hay una tarjeta desactivada con id vacío."}
		}
		if _, dup := seenDisabled[cardID]; dup {
			continue
		}
		seenDisabled[cardID] = struct{}{}
		uniqueDisabled = append(uniqueDisabled, cardID)
	}
	p.DisabledCardIDs = uniqueDisabled
	return nil
}

type savedCounts struct {
	progress      int
	logs          int
	disabledCards int
}

func (s *Server) saveProgress(ctx context.Context, userID string, p *progressPayload) (savedCounts, error) {
	cardSet := make(map[string]struct{})
	for _, item := range p.Progress {
		cardSet[item.CardID] = struct{}{}
	}
	for _, item := range p.Logs {
		cardSet[item.CardID] = struct{}{}
	}
	for _, cardID := range p.DisabledCardIDs {
		cardSet[cardID] = struct{}{}
	}
	cardIDs := make([]string, 0, len(cardSet))
	for cardID := range cardSet {
		cardIDs = append(cardIDs, cardID)
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return savedCounts{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if len(cardIDs) > 0 {
		rows, err := tx.Query(ctx, "SELECT id FROM cards WHERE id = ANY($1::text[])", cardIDs)
		if err != nil {
			return savedCounts{}, err
		}
		found := make(map[string]struct{}, len(cardIDs))
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return savedCounts{}, err
			}
			found[id] = struct{}{}
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return savedCounts{}, err
		}

		missing := make([]string, 0)
		for _, id := range cardIDs {
			if _, ok := found[id]; !ok {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			shown := missing
			suffix := ""
			if len(shown) > 10 {
				shown = shown[:10]
				suffix = "..."
			}
			return savedCounts{}, &validationError{
				http.StatusBadRequest,
				"Tarjetas desconocidas: " + strings.Join(shown, ", ") + suffix,
			}
		}
	}

	for _, query := range []string{
		"DELETE FROM user_progress WHERE user_id = $1::text::uuid",
		"DELETE FROM review_logs WHERE user_id = $1::text::uuid",
		"DELETE FROM user_disabled_cards WHERE user_id = $1::text::uuid",
	} {
		if _, err := tx.Exec(ctx, query, userID); err != nil {
			return savedCounts{}, err
		}
	}

	batch := &pgx.Batch{}
	for _, item := range p.Progress {
		var lastReviewed interface{}
		if item.LastReviewed != nil {
			lastReviewed = item.LastReviewed.Time.UTC()
		}
		batch.Queue(`
			INSERT INTO user_progress (
				user_id, card_id, ease, interval_days, reps, lapses,
				last_quality, due, last_reviewed, updated_at
			)
			VALUES ($1::text::uuid, $2, $3, $4, $5, $6, $7, $8, $9, now())
		`, userID, item.CardID, item.Ease, item.IntervalDays, item.Reps,
			item.Lapses, item.LastQuality, item.Due.Time.UTC(), lastReviewed)
	}
	for _, item := range p.Logs {
		batch.Queue(`
			INSERT INTO review_logs (user_id, card_id, quality, reviewed_at, interval_after)
			VALUES ($1::text::uuid, $2, $3, $4, $5)
		`, userID, item.CardID, item.Quality, item.ReviewedAt.Time.UTC(), item.IntervalAfter)
	}
	for _, cardID := range p.DisabledCardIDs {
		batch.Queue(`
			INSERT INTO user_disabled_cards (user_id, card_id, created_at)
			VALUES ($1::text::uuid, $2, now())
		`, userID, cardID)
	}

	if err := execBatch(ctx, tx, batch); err != nil {
		return savedCounts{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return savedCounts{}, err
	}
	return savedCounts{
		progress:      len(p.Progress),
		logs:          len(p.Logs),
		disabledCards: len(p.DisabledCardIDs),
	}, nil
}

func flexTimePtr(t *time.Time) *FlexTime {
	if t == nil {
		return nil
	}
	return &FlexTime{Time: t.UTC()}
}

func execBatch(ctx context.Context, tx pgx.Tx, batch *pgx.Batch) error {
	if batch.Len() == 0 {
		return nil
	}
	br := tx.SendBatch(ctx, batch)
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil {
			_ = br.Close()
			return err
		}
	}
	return br.Close()
}
