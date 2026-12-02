// internal/handlers/middleware.go
package handlers

import (
	"context"
	"errors"
	"log"
	"net/http"
	"runtime/debug"
	"time"

	"example.com/myserver/internal/models"
	"example.com/myserver/internal/repository"
)

const (
	sessionCookie = "session_id"
	sessionTTL    = 24 * time.Hour // сколько живёт сессия после входа
)

// contextKey - отдельный тип для ключа в context, чтобы ключ не совпал с ключами из других пакетов.
type contextKey string

const userKey contextKey = "user"

// userFromContext достаёт из контекста запроса пользователя, которого туда положил loadUser.
func userFromContext(ctx context.Context) (models.User, bool) {
	user, ok := ctx.Value(userKey).(models.User)
	return user, ok
}

// currentUserID возвращает id вошедшего пользователя (0, если никто не вошёл).
func currentUserID(r *http.Request) int {
	user, _ := userFromContext(r.Context())
	return user.ID
}

// ---------- логирование ----------

// statusRecorder оборачивает ResponseWriter и запоминает код ответа:
// у обычного ResponseWriter узнать, какой статус отправил обработчик, нельзя.
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (rec *statusRecorder) WriteHeader(code int) {
	if !rec.wroteHeader { // учитываем только первый вызов, как это делает net/http
		rec.status = code
		rec.wroteHeader = true
	}
	rec.ResponseWriter.WriteHeader(code)
}

func (rec *statusRecorder) Write(b []byte) (int, error) {
	rec.wroteHeader = true // если WriteHeader не вызывали, Write сам отправит статус 200
	return rec.ResponseWriter.Write(b)
}

// Unwrap нужен, чтобы http.ResponseController мог добраться до настоящего ResponseWriter.
func (rec *statusRecorder) Unwrap() http.ResponseWriter {
	return rec.ResponseWriter
}

// logRequests - middleware логирования: после обработки запроса пишет в консоль
// метод, путь, код ответа и время выполнения.
func logRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		next.ServeHTTP(rec, r)

		log.Printf("%s %s %d %s", r.Method, r.URL.Path, rec.status, time.Since(start).Round(time.Microsecond))
	})
}

// ---------- восстановление после паники ----------

// recoverPanic - middleware, который перехватывает панику в любом обработчике.
// Без него клиент получил бы оборванное соединение; с ним - страницу 500.
func (h *Handler) recoverPanic(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			rec := recover()
			if rec == nil {
				return
			}
			if rec == http.ErrAbortHandler {
				panic(rec) // это штатный способ прервать ответ, его пропускаем дальше
			}

			log.Printf("ПАНИКА: %v\n%s", rec, debug.Stack())
			h.showServerError(w, r)
		}()

		next.ServeHTTP(w, r)
	})
}

// ---------- авторизация ----------

// loadUser - middleware для всех запросов. Смотрит cookie с id сессии и, если сессия
// действует, кладёт пользователя в контекст запроса. Никого никуда не перенаправляет:
// гость просто проходит дальше без пользователя в контексте.
func (h *Handler) loadUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cookie, err := r.Cookie(sessionCookie)
		if err != nil {
			// cookie нет - значит, гость
			next.ServeHTTP(w, r)
			return
		}

		user, err := h.sessions.GetUser(cookie.Value)
		if err != nil && !errors.Is(err, repository.ErrNotFound) {
			h.serverError(w, r, err)
			return
		}
		if err == nil {
			ctx := context.WithValue(r.Context(), userKey, user)
			r = r.WithContext(ctx)
		}

		next.ServeHTTP(w, r)
	})
}

// requireAuth - middleware для страниц, закрытых от гостей: если пользователя в контексте
// нет (не входил или сессия истекла), отправляем на страницу входа.
func requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := userFromContext(r.Context()); !ok {
			http.Redirect(w, r, "/login", http.StatusSeeOther)
			return
		}
		next(w, r)
	}
}

// requireAuthAPI - то же, что requireAuth, но для JSON-эндпоинтов: гостю отвечаем
// кодом 401 и JSON-ошибкой, а не редиректом на HTML-страницу входа
// (fetch на клиенте не смог бы разобрать HTML как JSON).
func requireAuthAPI(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := userFromContext(r.Context()); !ok {
			writeJSONError(w, http.StatusUnauthorized, "требуется вход в систему")
			return
		}
		next(w, r)
	}
}
