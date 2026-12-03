// cmd/server/main.go
package main

import (
	"log"
	"net/http"
	"time"

	"example.com/myserver/internal/config"
	"example.com/myserver/internal/handlers"
	"example.com/myserver/internal/repository"
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		log.Fatal("ошибка настроек: ", err)
	}

	db, err := repository.OpenDB(cfg.DBPath, "migrations")
	if err != nil {
		log.Fatal("не удалось открыть базу данных: ", err)
	}
	defer db.Close()

	expenseRepo := repository.NewExpenseRepository(db)
	categoryRepo := repository.NewCategoryRepository(db)
	userRepo := repository.NewUserRepository(db)
	sessionRepo := repository.NewSessionRepository(db, cfg.SessionSecret)

	h, err := handlers.New(expenseRepo, categoryRepo, userRepo, sessionRepo, cfg.Debug)
	if err != nil {
		log.Fatal("не удалось загрузить шаблоны: ", err)
	}

	// таймауты защищают сервер от "зависших" клиентов, которые медленно присылают запрос
	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           h.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	log.Printf("Сервер запущен на http://localhost:%s (база: %s)", cfg.Port, cfg.DBPath)
	log.Fatal(server.ListenAndServe())
}
