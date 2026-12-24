package httpapi

import (
	"context"
	"log"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

type Card struct {
	ID         string   `json:"id"`
	DeckID     string   `json:"deckId"`
	Front      string   `json:"front"`
	Back       string   `json:"back"`
	Example    string   `json:"example"`
	Tags       []string `json:"tags"`
	SortOrder  int      `json:"sortOrder"`
	ImageFront string   `json:"imageFront"`
	ImageBack  string   `json:"imageBack"`
	Audio      string   `json:"audio"`
}

type Deck struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Exam        string `json:"exam"`
	Language    string `json:"language"`
	Description string `json:"description"`
	CardCount   int    `json:"cardCount"`
	Cards       []Card `json:"cards,omitempty"`
}

func (s *Server) handleListDecks(w http.ResponseWriter, r *http.Request) {
	includeCards := r.URL.Query().Get("cards") != "false"
	decks, err := s.loadDecks(r.Context(), "", includeCards)
	if err != nil {
		log.Printf("listar mazos: %v", err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"version": 1,
		"decks":   decks,
	})
}

func (s *Server) handleGetDeck(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimPrefix(r.URL.Path, "/api/v1/decks/")
	if id == "" || strings.Contains(id, "/") {
		writeError(w, http.StatusNotFound, "Mazo no encontrado.")
		return
	}
	decks, err := s.loadDecks(r.Context(), id, true)
	if err != nil {
		log.Printf("obtener mazo %s: %v", id, err)
		writeError(w, http.StatusInternalServerError, "Error interno del servidor.")
		return
	}
	if len(decks) == 0 {
		writeError(w, http.StatusNotFound, "Mazo no encontrado.")
		return
	}
	writeJSON(w, http.StatusOK, decks[0])
}

func (s *Server) loadDecks(ctx context.Context, deckID string, includeCards bool) ([]Deck, error) {
	decks := make([]Deck, 0)
	indexByID := make(map[string]int)

	var rows pgx.Rows
	var err error
	if deckID == "" {
		rows, err = s.pool.Query(ctx, `
			SELECT id, name, exam, language, description
			FROM decks
			ORDER BY sort_order, id
		`)
	} else {
		rows, err = s.pool.Query(ctx, `
			SELECT id, name, exam, language, description
			FROM decks
			WHERE id = $1
		`, deckID)
	}
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var deck Deck
		if err := rows.Scan(&deck.ID, &deck.Name, &deck.Exam, &deck.Language, &deck.Description); err != nil {
			rows.Close()
			return nil, err
		}
		if includeCards {
			deck.Cards = make([]Card, 0)
		}
		indexByID[deck.ID] = len(decks)
		decks = append(decks, deck)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	if len(decks) == 0 {
		return decks, nil
	}

	var cardRows pgx.Rows
	if deckID == "" {
		cardRows, err = s.pool.Query(ctx, `
			SELECT id, deck_id, front, back, example, COALESCE(tags, '{}'),
			       sort_order, front_image, back_image, audio
			FROM cards
			ORDER BY sort_order, id
		`)
	} else {
		cardRows, err = s.pool.Query(ctx, `
			SELECT id, deck_id, front, back, example, COALESCE(tags, '{}'),
			       sort_order, front_image, back_image, audio
			FROM cards
			WHERE deck_id = $1
			ORDER BY sort_order, id
		`, deckID)
	}
	if err != nil {
		return nil, err
	}
	defer cardRows.Close()

	for cardRows.Next() {
		var card Card
		if err := cardRows.Scan(
			&card.ID, &card.DeckID, &card.Front, &card.Back, &card.Example,
			&card.Tags, &card.SortOrder, &card.ImageFront, &card.ImageBack, &card.Audio,
		); err != nil {
			return nil, err
		}
		if card.Tags == nil {
			card.Tags = []string{}
		}
		idx, ok := indexByID[card.DeckID]
		if !ok {
			continue
		}
		decks[idx].CardCount++
		if includeCards {
			decks[idx].Cards = append(decks[idx].Cards, card)
		}
	}
	if err := cardRows.Err(); err != nil {
		return nil, err
	}
	return decks, nil
}
