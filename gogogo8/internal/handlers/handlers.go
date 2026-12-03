// internal/handlers/handlers.go
package handlers

import (
	"bytes"
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"time"

	"example.com/myserver/internal/models"
	"example.com/myserver/internal/repository"
)

// Handler хранит шаблоны и репозитории. SQL-запросов в обработчиках нет -
// они вызывают только методы репозиториев.
type Handler struct {
	repo       *repository.ExpenseRepository
	categories *repository.CategoryRepository
	users      *repository.UserRepository
	sessions   *repository.SessionRepository
	templates  map[string]*template.Template
	debug      bool // включает служебный маршрут /debug/panic
}

// PageData - данные, которые передаются в шаблоны.
type PageData struct {
	Title      string
	Expenses   []models.Expense
	Total      float64
	Form       ExpenseForm       // значения полей формы траты
	Errors     map[string]string // ошибки валидации: имя поля -> текст
	Categories []models.Category
	Filter     models.ExpenseFilter
	Action     string // куда отправляется форма
	Button     string // текст кнопки формы
	Year       int    // год по умолчанию на странице статистики

	Email     string // email вошедшего пользователя (показывается в шапке)
	FormEmail string // email, введённый в форму входа/регистрации
	Error     string // сообщение об ошибке
	Notice    string // информационное сообщение
}

// New загружает шаблоны. К каждой странице подключается общий layout.html.
func New(
	repo *repository.ExpenseRepository,
	categories *repository.CategoryRepository,
	users *repository.UserRepository,
	sessions *repository.SessionRepository,
	debug bool,
) (*Handler, error) {
	h := &Handler{
		repo:       repo,
		categories: categories,
		users:      users,
		sessions:   sessions,
		templates:  make(map[string]*template.Template),
		debug:      debug,
	}

	pages := []string{
		"list.html", "form.html", "about.html", "login.html", "register.html",
		"stats.html", "404.html", "500.html",
	}
	for _, page := range pages {
		t, err := template.ParseFiles("web/templates/layout.html", "web/templates/"+page)
		if err != nil {
			return nil, err
		}
		h.templates[page] = t
	}
	return h, nil
}

// Routes регистрирует маршруты и оборачивает их в middleware.
func (h *Handler) Routes() http.Handler {
	mux := http.NewServeMux()

	// страницы, доступные всем
	mux.HandleFunc("GET /about", h.About)
	mux.HandleFunc("GET /ping", h.Ping)
	mux.HandleFunc("GET /register", h.RegisterForm)
	mux.HandleFunc("POST /register", h.Register)
	mux.HandleFunc("GET /login", h.LoginForm)
	mux.HandleFunc("POST /login", h.Login)
	mux.HandleFunc("POST /logout", h.Logout)

	// служебный маршрут для проверки recover: работает только при DEBUG=true в настройках
	if h.debug {
		mux.HandleFunc("GET /debug/panic", h.DebugPanic)
	}

	// страницы с тратами - только для вошедших пользователей (обёрнуты в requireAuth)
	mux.Handle("GET /{$}", requireAuth(h.List))
	mux.Handle("GET /expenses/new", requireAuth(h.NewForm))
	mux.Handle("POST /expenses", requireAuth(h.Create))
	mux.Handle("GET /expenses/{id}/edit", requireAuth(h.EditForm))
	mux.Handle("POST /expenses/{id}/edit", requireAuth(h.Update))
	mux.Handle("POST /expenses/{id}/delete", requireAuth(h.Delete))
	mux.Handle("GET /stats", requireAuth(h.StatsPage))
	mux.Handle("GET /export", requireAuth(h.ExportCSV))

	// JSON-эндпоинты статистики (для гостей отвечают 401, а не редиректом)
	mux.Handle("GET /api/stats/by-category", requireAuthAPI(h.StatsByCategory))
	mux.Handle("GET /api/stats/by-month", requireAuthAPI(h.StatsByMonth))

	// все остальные GET-адреса, которых нет выше, - наша страница 404
	mux.HandleFunc("GET /", h.NotFound)

	root := http.NewServeMux()

	// CSS отдаём без проверки сессии
	root.Handle("/static/", http.StripPrefix("/static/", http.FileServer(http.Dir("web/static"))))

	// Остальные запросы проходят через loadUser, а дальше - через requireAuth (там, где он указан).
	root.Handle("/", h.loadUser(mux))

	// Порядок вызова при запросе (снаружи внутрь):
	// logRequests -> recoverPanic -> loadUser -> requireAuth -> обработчик
	// Логирование снаружи, чтобы в лог попал и код 500, который выставит recoverPanic.
	return logRequests(h.recoverPanic(root))
}

// render показывает страницу с кодом 200.
func (h *Handler) render(w http.ResponseWriter, r *http.Request, page string, data PageData) {
	h.renderStatus(w, r, http.StatusOK, page, data)
}

// renderStatus собирает страницу из layout и шаблона страницы и отвечает с указанным кодом.
func (h *Handler) renderStatus(w http.ResponseWriter, r *http.Request, status int, page string, data PageData) {
	t, ok := h.templates[page]
	if !ok {
		log.Println("шаблон не найден:", page)
		http.Error(w, "внутренняя ошибка сервера", http.StatusInternalServerError)
		return
	}

	// если пользователь вошёл, в шапке показываем его email
	if user, ok := userFromContext(r.Context()); ok {
		data.Email = user.Email
	}

	// сначала рендерим в буфер, чтобы при ошибке не отправить пользователю половину страницы
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, "layout", data); err != nil {
		// serverError отсюда звать нельзя: он сам рендерит шаблон и мог бы зациклиться,
		// поэтому здесь отвечаем обычным текстом
		log.Println("ошибка шаблона", page, ":", err)
		http.Error(w, "внутренняя ошибка сервера", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	buf.WriteTo(w)
}

// serverError пишет ошибку в лог и показывает пользователю страницу 500.
func (h *Handler) serverError(w http.ResponseWriter, r *http.Request, err error) {
	log.Println("ошибка:", err)
	h.showServerError(w, r)
}

// showServerError показывает страницу 500 (текст ошибки пользователю не показываем).
func (h *Handler) showServerError(w http.ResponseWriter, r *http.Request) {
	h.renderStatus(w, r, http.StatusInternalServerError, "500.html", PageData{Title: "Ошибка сервера"})
}

// NotFound показывает страницу 404.
func (h *Handler) NotFound(w http.ResponseWriter, r *http.Request) {
	h.renderStatus(w, r, http.StatusNotFound, "404.html", PageData{Title: "Страница не найдена"})
}

// showForm добавляет в данные список категорий и показывает форму траты.
func (h *Handler) showForm(w http.ResponseWriter, r *http.Request, status int, data PageData) {
	categories, err := h.categories.GetAll()
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	data.Categories = categories
	if data.Errors == nil {
		data.Errors = map[string]string{}
	}
	h.renderStatus(w, r, status, "form.html", data)
}

// newFormPage - данные для формы добавления траты.
func newFormPage(form ExpenseForm, errs map[string]string) PageData {
	return PageData{
		Title:  "Новая трата",
		Form:   form,
		Errors: errs,
		Action: "/expenses",
		Button: "Добавить",
	}
}

// editFormPage - данные для формы редактирования траты с номером id.
func editFormPage(id int, form ExpenseForm, errs map[string]string) PageData {
	return PageData{
		Title:  "Редактирование траты",
		Form:   form,
		Errors: errs,
		Action: fmt.Sprintf("/expenses/%d/edit", id),
		Button: "Сохранить",
	}
}

// List показывает список трат текущего пользователя с фильтрами.
func (h *Handler) List(w http.ResponseWriter, r *http.Request) {
	filter := readFilter(r)

	pageError := ""
	if filter.DateFrom != "" && filter.DateTo != "" && filter.DateFrom > filter.DateTo {
		pageError = "Дата «с» позже даты «по», поэтому ничего не найдено"
	}

	categories, err := h.categories.GetAll()
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	expenses, err := h.repo.GetAll(currentUserID(r), filter)
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	total := 0.0
	for _, e := range expenses {
		total += e.Amount
	}

	h.render(w, r, "list.html", PageData{
		Title:      "Список трат",
		Expenses:   expenses,
		Total:      total,
		Categories: categories,
		Filter:     filter,
		Error:      pageError,
	})
}

// NewForm показывает пустую форму добавления траты.
func (h *Handler) NewForm(w http.ResponseWriter, r *http.Request) {
	form := ExpenseForm{Date: time.Now().Format(dateLayout)}
	h.showForm(w, r, http.StatusOK, newFormPage(form, nil))
}

// Create проверяет данные формы и сохраняет трату. При ошибках ввода
// форма показывается снова с введёнными значениями и текстами ошибок.
func (h *Handler) Create(w http.ResponseWriter, r *http.Request) {
	form, ok := readExpenseForm(w, r)
	if !ok {
		errs := map[string]string{"form": formReadError}
		h.showForm(w, r, http.StatusBadRequest, newFormPage(form, errs))
		return
	}

	e, errs, err := h.validateExpense(form)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if len(errs) > 0 {
		h.showForm(w, r, http.StatusBadRequest, newFormPage(form, errs))
		return
	}

	// id пользователя берём из контекста (его туда положил loadUser), а не из формы -
	// иначе можно было бы подделать запрос и добавить трату от имени другого человека
	if _, err := h.repo.Create(currentUserID(r), e); err != nil {
		h.serverError(w, r, err)
		return
	}

	// Post/Redirect/Get: после POST отправляем пользователя на GET-страницу,
	// чтобы при обновлении страницы форма не отправлялась повторно.
	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// EditForm показывает форму редактирования с уже заполненными полями.
func (h *Handler) EditForm(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		h.NotFound(w, r)
		return
	}

	e, err := h.repo.GetByID(id, currentUserID(r))
	if errors.Is(err, repository.ErrNotFound) {
		h.NotFound(w, r) // трата не найдена или принадлежит другому пользователю
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	h.showForm(w, r, http.StatusOK, editFormPage(id, expenseToForm(e), nil))
}

// Update проверяет данные формы и сохраняет изменения траты.
func (h *Handler) Update(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		h.NotFound(w, r)
		return
	}
	userID := currentUserID(r)

	// сначала убеждаемся, что такая трата есть и она принадлежит этому пользователю
	_, err = h.repo.GetByID(id, userID)
	if errors.Is(err, repository.ErrNotFound) {
		h.NotFound(w, r)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	form, ok := readExpenseForm(w, r)
	if !ok {
		errs := map[string]string{"form": formReadError}
		h.showForm(w, r, http.StatusBadRequest, editFormPage(id, form, errs))
		return
	}

	e, errs, err := h.validateExpense(form)
	if err != nil {
		h.serverError(w, r, err)
		return
	}
	if len(errs) > 0 {
		h.showForm(w, r, http.StatusBadRequest, editFormPage(id, form, errs))
		return
	}
	e.ID = id

	err = h.repo.Update(userID, e)
	if errors.Is(err, repository.ErrNotFound) {
		h.NotFound(w, r)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// Delete удаляет трату. Подтверждение показывает браузер (см. list.html).
func (h *Handler) Delete(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		h.NotFound(w, r)
		return
	}

	err = h.repo.Delete(id, currentUserID(r))
	if errors.Is(err, repository.ErrNotFound) {
		h.NotFound(w, r)
		return
	}
	if err != nil {
		h.serverError(w, r, err)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// About - страница с описанием проекта.
func (h *Handler) About(w http.ResponseWriter, r *http.Request) {
	h.render(w, r, "about.html", PageData{Title: "О проекте"})
}

// Ping отвечает pong. Маршрут зарегистрирован как "GET /ping", поэтому на другие методы
// ServeMux сам отвечает кодом 405 и заголовком Allow.
func (h *Handler) Ping(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "pong")
}

// DebugPanic специально вызывает панику, чтобы показать работу recoverPanic.
func (h *Handler) DebugPanic(w http.ResponseWriter, r *http.Request) {
	panic("искусственная паника для проверки middleware recover")
}

// categoryExists проверяет, что категория с таким id есть в базе.
func (h *Handler) categoryExists(id int) (bool, error) {
	_, err := h.categories.GetByID(id)
	if errors.Is(err, repository.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

// readFilter достаёт фильтры из query-параметров: /?category=2&from=2026-10-01&to=2026-10-31.
// Все параметры необязательные: если параметра нет (или он некорректный), фильтр не применяется.
func readFilter(r *http.Request) models.ExpenseFilter {
	query := r.URL.Query()

	var f models.ExpenseFilter

	if id, err := strconv.Atoi(query.Get("category")); err == nil && id > 0 {
		f.CategoryID = id
	}
	f.DateFrom = validDate(query.Get("from"))
	f.DateTo = validDate(query.Get("to"))

	return f
}

// validDate возвращает строку, если это дата в формате ГГГГ-ММ-ДД, иначе пустую строку.
func validDate(s string) string {
	if _, err := time.Parse(dateLayout, s); err != nil {
		return ""
	}
	return s
}
