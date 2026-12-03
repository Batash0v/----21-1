// internal/repository/session_repository.go
package repository

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"time"

	"example.com/myserver/internal/models"
)

// SessionRepository - SQL-запросы для таблицы sessions.
// Сессии хранятся в базе, поэтому переживают перезапуск сервера.
//
// В cookie у пользователя лежит случайный идентификатор сессии, а в базе - только его
// HMAC-хэш с секретным ключом. Если файл базы кто-то украдёт, по хэшам он не сможет
// подобрать cookie и войти под чужим именем.
type SessionRepository struct {
	db     *sql.DB
	secret string
}

func NewSessionRepository(db *sql.DB, secret string) *SessionRepository {
	return &SessionRepository{db: db, secret: secret}
}

// newSessionID создаёт случайный идентификатор сессии, который нельзя угадать.
func newSessionID() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// hash считает HMAC-SHA256 идентификатора сессии с секретным ключом из настроек.
// При смене SESSION_SECRET старые cookie перестают подходить: все выходят из системы.
func (r *SessionRepository) hash(sessionID string) string {
	mac := hmac.New(sha256.New, []byte(r.secret))
	mac.Write([]byte(sessionID))
	return hex.EncodeToString(mac.Sum(nil))
}

// Create создаёт сессию на время ttl. Возвращает идентификатор для cookie
// (в базу при этом пишется только его хэш) и время окончания сессии.
func (r *SessionRepository) Create(userID int, ttl time.Duration) (string, time.Time, error) {
	id, err := newSessionID()
	if err != nil {
		return "", time.Time{}, err
	}

	expires := time.Now().Add(ttl)
	_, err = r.db.Exec(
		"INSERT INTO sessions (session_id, user_id, expires_at) VALUES (?, ?, ?)",
		r.hash(id), userID, expires.Unix(),
	)
	if err != nil {
		return "", time.Time{}, err
	}

	return id, expires, nil
}

// GetUser возвращает владельца сессии. Если сессии нет или она истекла - ErrNotFound.
func (r *SessionRepository) GetUser(sessionID string) (models.User, error) {
	var u models.User

	// срок действия проверяется прямо в запросе: expires_at > текущее время
	err := r.db.QueryRow(
		`SELECT u.id, u.email
		 FROM sessions s
		 JOIN users u ON u.id = s.user_id
		 WHERE s.session_id = ? AND s.expires_at > ?`,
		r.hash(sessionID), time.Now().Unix(),
	).Scan(&u.ID, &u.Email)

	if errors.Is(err, sql.ErrNoRows) {
		return u, ErrNotFound
	}
	return u, err
}

// Delete удаляет сессию (выход из системы).
func (r *SessionRepository) Delete(sessionID string) error {
	_, err := r.db.Exec("DELETE FROM sessions WHERE session_id = ?", r.hash(sessionID))
	return err
}

// DeleteExpired удаляет все просроченные сессии, чтобы таблица не росла.
func (r *SessionRepository) DeleteExpired() error {
	_, err := r.db.Exec("DELETE FROM sessions WHERE expires_at <= ?", time.Now().Unix())
	return err
}
