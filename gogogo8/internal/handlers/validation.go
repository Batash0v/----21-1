// internal/handlers/validation.go
package handlers

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"example.com/myserver/internal/models"
)

const (
	dateLayout        = "2006-01-02"
	maxAmount         = 1000000000 // больше миллиарда рублей за одну трату - явная ошибка ввода
	maxDescriptionLen = 200        // в символах
	formReadError     = "Не удалось прочитать данные формы, попробуйте ещё раз"
)

// amountRe: целое число или число с точкой и 1-2 знаками после неё: 250, 99.90, 0.5
// Так отсекаются буквы, "1e5", "NaN", "Inf" и числа с тремя знаками после точки.
var amountRe = regexp.MustCompile(`^\d+(\.\d{1,2})?$`)

// ExpenseForm - значения полей формы в том виде, как их ввёл пользователь (строками).
// Строки нужны, чтобы при ошибке показать в форме именно то, что человек набрал,
// даже если это не число и не дата.
type ExpenseForm struct {
	Amount      string
	Description string
	Date        string
	CategoryID  int
}

// expenseToForm превращает трату из базы в значения для формы редактирования.
func expenseToForm(e models.Expense) ExpenseForm {
	return ExpenseForm{
		Amount:      fmt.Sprintf("%.2f", e.Amount),
		Description: e.Description,
		Date:        e.Date,
		CategoryID:  e.CategoryID,
	}
}

// readExpenseForm читает поля формы как есть, без проверки.
// Если форму прочитать не удалось (слишком большое или битое тело запроса), ok = false.
func readExpenseForm(w http.ResponseWriter, r *http.Request) (form ExpenseForm, ok bool) {
	// ограничиваем размер тела запроса: 1 МБ для формы с тремя полями более чем достаточно
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	if err := r.ParseForm(); err != nil {
		return ExpenseForm{}, false
	}

	categoryID, err := strconv.Atoi(strings.TrimSpace(r.FormValue("category_id")))
	if err != nil {
		categoryID = 0
	}

	return ExpenseForm{
		Amount:      r.FormValue("amount"),
		Description: r.FormValue("description"),
		Date:        r.FormValue("date"),
		CategoryID:  categoryID,
	}, true
}

// validateExpense проверяет все поля на стороне сервера.
// Возвращает трату (если ошибок нет) и карту ошибок: ключ - имя поля, значение - текст для пользователя.
// Третье значение - ошибка базы данных (это уже не ошибка ввода, а ошибка сервера).
func (h *Handler) validateExpense(f ExpenseForm) (models.Expense, map[string]string, error) {
	var e models.Expense
	errs := make(map[string]string)

	// --- сумма ---
	amountStr := strings.Replace(strings.TrimSpace(f.Amount), ",", ".", 1) // 12,50 -> 12.50
	switch {
	case amountStr == "":
		errs["amount"] = "Введите сумму"
	case strings.HasPrefix(amountStr, "-"):
		errs["amount"] = "Сумма не может быть отрицательной"
	case !amountRe.MatchString(amountStr):
		errs["amount"] = "Сумма должна быть числом, например 250 или 99.90 (не больше двух знаков после точки)"
	default:
		amount, err := strconv.ParseFloat(amountStr, 64)
		switch {
		case err != nil || amount > maxAmount:
			errs["amount"] = "Сумма слишком большая (максимум 1 000 000 000)"
		case amount <= 0:
			errs["amount"] = "Сумма должна быть больше нуля"
		default:
			e.Amount = amount
		}
	}

	// --- описание ---
	description := strings.TrimSpace(f.Description)
	switch {
	case description == "":
		errs["description"] = "Введите описание"
	case utf8.RuneCountInString(description) > maxDescriptionLen:
		errs["description"] = fmt.Sprintf("Описание слишком длинное (максимум %d символов)", maxDescriptionLen)
	default:
		e.Description = description
	}

	// --- дата ---
	date := strings.TrimSpace(f.Date)
	parsed, err := time.Parse(dateLayout, date) // заодно отсекает несуществующие даты вроде 2026-02-30
	switch {
	case date == "":
		errs["date"] = "Укажите дату"
	case err != nil:
		errs["date"] = "Дата должна быть настоящей и в формате ГГГГ-ММ-ДД"
	case parsed.Year() < 2000:
		errs["date"] = "Дата не может быть раньше 2000 года"
	case date > time.Now().Format(dateLayout): // строки в формате ГГГГ-ММ-ДД сравниваются как даты
		errs["date"] = "Дата не может быть в будущем"
	default:
		e.Date = date
	}

	// --- категория ---
	if f.CategoryID <= 0 {
		errs["category"] = "Выберите категорию"
	} else {
		exists, err := h.categoryExists(f.CategoryID)
		if err != nil {
			return e, nil, err
		}
		if !exists {
			errs["category"] = "Такой категории нет"
		} else {
			e.CategoryID = f.CategoryID
		}
	}

	return e, errs, nil
}
