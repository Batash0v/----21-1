// internal/handlers/export.go
package handlers

import (
	"encoding/csv"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

const (
	// Разделитель полей. Русскоязычный Excel ожидает ";" (запятая у него - десятичный знак).
	// Для английского Excel и большинства программ замените на ',' (и в formatAmount на точку).
	csvDelimiter = ';'

	// Маркер UTF-8 в начале файла. Без него Excel на Windows показывает кириллицу "кракозябрами".
	utf8BOM = "\xEF\xBB\xBF"
)

// ExportCSV отдаёт траты текущего пользователя файлом CSV: /export
// Понимает те же фильтры, что и список (?category=..&from=..&to=..), поэтому
// кнопка "Скачать CSV" на странице списка выгружает ровно то, что видно на экране.
func (h *Handler) ExportCSV(w http.ResponseWriter, r *http.Request) {
	filter := readFilter(r)

	// userID берём из контекста: в файл попадают только траты вошедшего пользователя
	expenses, err := h.repo.GetAll(currentUserID(r), filter)
	if err != nil {
		h.serverError(w, r, err) // пока ничего не отправлено, можно ответить страницей 500
		return
	}

	filename := "expenses_" + time.Now().Format(dateLayout) + ".csv"

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	// attachment - скачать как файл, а не показывать в браузере; filename - имя при сохранении
	w.Header().Set("Content-Disposition", `attachment; filename="`+filename+`"`)

	if _, err := w.Write([]byte(utf8BOM)); err != nil {
		log.Println("ошибка записи CSV:", err)
		return
	}

	writer := csv.NewWriter(w)
	writer.Comma = csvDelimiter

	writer.Write([]string{"Дата", "Категория", "Описание", "Сумма"})
	for _, e := range expenses {
		writer.Write([]string{
			e.Date,
			safeCSVCell(e.CategoryName),
			safeCSVCell(e.Description),
			formatAmount(e.Amount),
		})
	}

	// Flush сбрасывает буфер в ответ, Error показывает, была ли ошибка при любой записи
	writer.Flush()
	if err := writer.Error(); err != nil {
		log.Println("ошибка записи CSV:", err)
	}
}

// formatAmount: 1234.5 -> "1234,50" (десятичная запятая, как ожидает русскоязычный Excel).
func formatAmount(amount float64) string {
	return strings.Replace(fmt.Sprintf("%.2f", amount), ".", ",", 1)
}

// safeCSVCell защищает от "CSV-инъекции". Если ячейка начинается с = + - @, Excel может
// принять её за формулу и выполнить (например, описание "=HYPERLINK(...)").
// Добавленный в начало апостроф заставляет Excel считать содержимое обычным текстом.
func safeCSVCell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
