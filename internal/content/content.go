package content

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed verbs.json
var verbsJSON []byte

type contentFile struct {
	Version int           `json:"version"`
	Exam    string        `json:"exam"`
	Decks   []contentDeck `json:"decks"`
}

type contentDeck struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description"`
	Cards       []contentCard `json:"cards"`
}

type contentCard struct {
	ID         string   `json:"id"`
	Front      string   `json:"front"`
	Back       string   `json:"back"`
	Example    string   `json:"example"`
	ImageFront string   `json:"imageFront"`
	ImageBack  string   `json:"imageBack"`
	Audio      string   `json:"audio"`
	Tags       []string `json:"tags"`
}

// Seed carga el contenido embebido (mazos y tarjetas) de forma idempotente.
// Devuelve la cantidad de tarjetas importadas.
func Seed(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var data contentFile
	if err := json.Unmarshal(verbsJSON, &data); err != nil {
		return 0, fmt.Errorf("leer contenido embebido: %w", err)
	}
	if len(data.Decks) == 0 {
		return 0, nil
	}

	tx, err := pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("iniciar transacción de contenido: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	batch := &pgx.Batch{}
	deckIDs := make([]string, 0, len(data.Decks))
	cardIDs := make([]string, 0, len(data.Decks)*100)
	deckOrder := 0
	cardOrder := 0

	for _, deck := range data.Decks {
		deckIDs = append(deckIDs, deck.ID)
		batch.Queue(`
			INSERT INTO decks (id, name, exam, language, description, sort_order, updated_at)
			VALUES ($1, $2, $3, $4, $5, $6, now())
			ON CONFLICT (id) DO UPDATE SET
				name = EXCLUDED.name,
				exam = EXCLUDED.exam,
				language = EXCLUDED.language,
				description = EXCLUDED.description,
				sort_order = EXCLUDED.sort_order,
				updated_at = now()
		`, deck.ID, deck.Name, data.Exam, "en", deck.Description, deckOrder)
		deckOrder++

		for _, card := range deck.Cards {
			tags := card.Tags
			if tags == nil {
				tags = []string{}
			}
			cardIDs = append(cardIDs, card.ID)
			batch.Queue(`
				INSERT INTO cards (
					id, deck_id, front, back, example, tags,
					front_image, back_image, audio, sort_order, updated_at
				)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, now())
				ON CONFLICT (id) DO UPDATE SET
					deck_id = EXCLUDED.deck_id,
					front = EXCLUDED.front,
					back = EXCLUDED.back,
					example = EXCLUDED.example,
					tags = EXCLUDED.tags,
					front_image = EXCLUDED.front_image,
					back_image = EXCLUDED.back_image,
					audio = EXCLUDED.audio,
					sort_order = EXCLUDED.sort_order,
					updated_at = now()
			`, card.ID, deck.ID, card.Front, card.Back, card.Example, tags,
				card.ImageFront, card.ImageBack, card.Audio, cardOrder)
			cardOrder++
		}
	}

	// Elimina tarjetas y mazos que ya no forman parte del contenido.
	batch.Queue("DELETE FROM cards WHERE NOT (id = ANY($1::text[]))", cardIDs)
	batch.Queue("DELETE FROM decks WHERE NOT (id = ANY($1::text[]))", deckIDs)

	if err := execBatch(ctx, tx, batch); err != nil {
		return 0, fmt.Errorf("guardar contenido: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("confirmar contenido: %w", err)
	}
	return len(cardIDs), nil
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
