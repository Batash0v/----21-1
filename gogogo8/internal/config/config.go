// internal/config/config.go
package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const envFile = ".env"

// Config - настройки приложения. Значения берутся только из переменных окружения
// (или из файла .env), в коде нет ни порта, ни пути к базе, ни секретов.
type Config struct {
	Port          string // порт сервера, например 8080
	DBPath        string // путь к файлу базы данных SQLite
	SessionSecret string // секретный ключ для защиты идентификаторов сессий
	Debug         bool   // включает служебные маршруты для проверки (необязательная настройка)
}

// Load читает .env (если он есть), затем переменные окружения, и проверяет их.
func Load() (Config, error) {
	if err := loadDotEnv(envFile); err != nil {
		return Config{}, fmt.Errorf("не удалось прочитать %s: %w", envFile, err)
	}

	cfg := Config{
		Port:          strings.TrimSpace(os.Getenv("PORT")),
		DBPath:        strings.TrimSpace(os.Getenv("DB_PATH")),
		SessionSecret: strings.TrimSpace(os.Getenv("SESSION_SECRET")),
		Debug:         parseBool(os.Getenv("DEBUG")),
	}

	// три обязательные переменные: если какой-то нет, сразу говорим какой
	var missing []string
	if cfg.Port == "" {
		missing = append(missing, "PORT")
	}
	if cfg.DBPath == "" {
		missing = append(missing, "DB_PATH")
	}
	if cfg.SessionSecret == "" {
		missing = append(missing, "SESSION_SECRET")
	}
	if len(missing) > 0 {
		return Config{}, fmt.Errorf(
			"не заданы переменные окружения: %s (создайте файл %s по образцу .env.example)",
			strings.Join(missing, ", "), envFile,
		)
	}

	port, err := strconv.Atoi(cfg.Port)
	if err != nil || port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("PORT должен быть числом от 1 до 65535, а сейчас %q", cfg.Port)
	}

	if len(cfg.SessionSecret) < 16 {
		return Config{}, errors.New("SESSION_SECRET слишком короткий: нужно не меньше 16 символов")
	}

	return cfg, nil
}

// parseBool превращает "true", "1", "yes" (в любом регистре) в true, всё остальное - в false.
func parseBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "true", "1", "yes":
		return true
	}
	return false
}

// loadDotEnv читает файл вида КЛЮЧ=ЗНАЧЕНИЕ и кладёт значения в переменные окружения.
// Если файла нет - это не ошибка (переменные можно задать и средствами системы).
// Уже заданные в системе переменные не перезаписываются: настройки системы важнее файла.
func loadDotEnv(path string) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}

	// Блокнот Windows сохраняет UTF-8 с невидимым маркером BOM в начале - убираем его
	content := strings.TrimPrefix(string(data), "\ufeff")

	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line) // заодно убирает \r из переводов строки Windows
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}

		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)

		// значение можно писать в кавычках: SESSION_SECRET="abc def"
		if len(value) >= 2 {
			first, last := value[0], value[len(value)-1]
			if (first == '"' && last == '"') || (first == '\'' && last == '\'') {
				value = value[1 : len(value)-1]
			}
		}

		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		if err := os.Setenv(key, value); err != nil {
			return err
		}
	}

	return nil
}
