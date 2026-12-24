package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/content"
	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/database"
	"github.com/DesarrolladorWeb-dev/backend_go_cards/internal/httpapi"
)

func main() {
	log.SetFlags(log.LstdFlags | log.LUTC)

	databaseURL := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if databaseURL == "" {
		log.Fatal("Falta la variable de entorno DATABASE_URL")
	}
	port := strings.TrimSpace(os.Getenv("PORT"))
	if port == "" {
		port = "8080"
	}
	port = strings.TrimPrefix(port, ":")

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	startupCtx, cancelStartup := context.WithTimeout(ctx, 30*time.Second)
	defer cancelStartup()

	pool, err := database.Open(startupCtx, databaseURL)
	if err != nil {
		log.Fatalf("No se pudo conectar a la base de datos: %v", err)
	}
	defer pool.Close()

	if err := database.Migrate(startupCtx, pool); err != nil {
		log.Fatalf("No se pudieron aplicar las migraciones: %v", err)
	}
	cards, err := content.Seed(startupCtx, pool)
	if err != nil {
		log.Fatalf("No se pudo cargar el contenido: %v", err)
	}
	log.Printf("Base de datos lista (%d tarjetas de contenido)", cards)

	server := &http.Server{
		Addr:              ":" + port,
		Handler:           httpapi.New(pool),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	serverErr := make(chan error, 1)
	go func() {
		log.Printf("API de LingoCards escuchando en :%s", port)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErr <- err
			return
		}
		serverErr <- nil
	}()

	select {
	case err := <-serverErr:
		if err != nil {
			log.Fatalf("Error del servidor HTTP: %v", err)
		}
	case <-ctx.Done():
		log.Print("Apagando servidor...")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			log.Printf("Error al apagar: %v", err)
		}
	}
}
