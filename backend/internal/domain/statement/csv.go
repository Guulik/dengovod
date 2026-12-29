package statement

import (
	"encoding/csv"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/alshatilov/dengovod/backend/internal/domain"
)

var columns = map[string]string{
	"дата": "date", "дата операции": "date", "date": "date", "operation date": "date",
	"сумма": "amount", "сумма операции": "amount", "amount": "amount",
	"описание": "description", "назначение платежа": "description", "description": "description",
	"валюта": "currency", "валюта операции": "currency", "currency": "currency",
	"статус": "status", "status": "status",
}

type layout map[string]int

func openCSV(text string) (*csv.Reader, layout, error) {
	text = strings.TrimPrefix(text, "\ufeff")
	for _, sep := range []rune{';', ','} {
		reader := csv.NewReader(strings.NewReader(text))
		reader.Comma = sep
		reader.FieldsPerRecord = -1
		header, err := reader.Read()
		if err != nil || len(header) < 3 || len(header) > 5 {
			continue
		}
		fields := layout{}
		for i, h := range header {
			name := columns[strings.ToLower(strings.TrimSpace(h))]
			if _, exists := fields[name]; name == "" || exists {
				break
			}
			fields[name] = i
		}
		_, date := fields["date"]
		_, amount := fields["amount"]
		_, description := fields["description"]
		if len(fields) == len(header) && date && amount && description {
			return reader, fields, nil
		}
	}
	return nil, nil, domain.Validation("csv", "Нужны уникальные столбцы Дата, Сумма, Описание. Допустимы также Валюта и Статус. Разделитель — точка с запятой или запятая.")
}

var rubles = regexp.MustCompile(`^([+-]?)([0-9]+)(?:[.,]([0-9]{1,2}))?$`)

func kopecks(value string) (int64, bool) {
	m := rubles.FindStringSubmatch(value)
	if m == nil {
		return 0, false
	}
	n, err := strconv.ParseInt(m[2]+(m[3] + "00")[:2], 10, 64)
	if err != nil || n == 0 || n > domain.MaxMoney {
		return 0, false
	}
	if m[1] == "-" {
		return -n, true
	}
	return n, true
}

func timestamp(value string) (time.Time, bool) {
	if len(value) == 10 {
		value += " 12:00"
	}
	for _, fmt := range []string{"02.01.2006 15:04", "02.01.2006 15:04:05", "2006-01-02 15:04", "2006-01-02 15:04:05"} {
		t, err := time.ParseInLocation(fmt, value, domain.Moscow)
		if err == nil && t.Year() >= 100 && t.Format(fmt) == value {
			return t, true
		}
	}
	return time.Time{}, false
}

type entry struct {
	at      time.Time
	amount  int64
	comment string
}

func (f layout) parse(record []string, before domain.CalendarDate) (entry, string) {
	if len(record) != len(f) {
		return entry{}, "Число полей не совпадает с заголовком"
	}
	get := func(name string) string { return strings.TrimSpace(record[f[name]]) }
	if _, ok := f["currency"]; ok {
		switch strings.ToUpper(get("currency")) {
		case "RUB", "RUR", "₽":
		default:
			return entry{}, "Ожидается валюта RUB"
		}
	}
	if _, ok := f["status"]; ok {
		switch strings.ToLower(get("status")) {
		case "успешно", "успех", "выполнено", "success", "completed", "ok":
		default:
			return entry{}, "Операция не имеет успешного статуса"
		}
	}
	at, ok := timestamp(get("date"))
	if !ok {
		return entry{}, "Проверьте дату с 0100 года и московское время"
	}
	if !domain.DateFromTime(at).Before(before) {
		return entry{}, "Дата должна быть раньше дня последней сверки"
	}
	amount, ok := kopecks(get("amount"))
	if !ok {
		return entry{}, "Укажите ненулевую сумму в рублях в допустимом диапазоне с точностью до копейки"
	}
	comment := get("description")
	if comment == "" || strings.IndexFunc(comment, unicode.IsControl) >= 0 || strings.ContainsRune(comment, unicode.ReplacementChar) {
		return entry{}, "Нужно непустое описание без управляющих символов в UTF-8"
	}
	return entry{at, amount, comment}, ""
}
