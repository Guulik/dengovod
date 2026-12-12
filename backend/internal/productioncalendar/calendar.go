package productioncalendar

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const NormalizerVersion = 1
const MaxSourceBytes = 1 << 20

var ErrYearUnavailable = errors.New("production calendar year is not verified")
var ErrUnavailable = errors.New("published production calendar is damaged")
var yearPattern = regexp.MustCompile(`^[0-9]{4}$`)
var digestPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)

func ParseYear(value string) (int, error) {
	if !yearPattern.MatchString(value) {
		return 0, fmt.Errorf("year must contain exactly four digits")
	}
	year, _ := strconv.Atoi(value)
	if year < 1 {
		return 0, fmt.Errorf("year must be between 0001 and 9999")
	}
	return year, nil
}

type Source struct {
	Name        string    `json:"name"`
	URL         string    `json:"url"`
	RetrievedAt time.Time `json:"retrieved_at"`
	SourceDate  *string   `json:"source_date"`
	SHA256      string    `json:"sha256"`
}
type Month struct {
	Month         int `json:"month"`
	WorkingDays   int `json:"working_days"`
	ShortenedDays int `json:"shortened_days"`
}
type Day struct {
	Date            string  `json:"date"`
	Type            string  `json:"type"`
	HolidayTitle    *string `json:"holiday_title"`
	TransferredFrom *string `json:"transferred_from"`
}
type Calendar struct {
	Country  string  `json:"country"`
	Schedule string  `json:"schedule"`
	Year     int     `json:"year"`
	Status   string  `json:"status"`
	Revision string  `json:"revision"`
	Source   Source  `json:"source"`
	Months   []Month `json:"months"`
	Days     []Day   `json:"days"`
}

type xmlHoliday struct {
	ID           string     `xml:"id,attr"`
	Title        string     `xml:"title,attr"`
	UnknownAttrs []xml.Attr `xml:",any,attr"`
	Unknown      []xml.Name `xml:",any"`
}
type xmlDay struct {
	Date         string     `xml:"d,attr"`
	Type         string     `xml:"t,attr"`
	Holiday      string     `xml:"h,attr"`
	From         string     `xml:"f,attr"`
	UnknownAttrs []xml.Attr `xml:",any,attr"`
	Unknown      []xml.Name `xml:",any"`
}
type xmlCalendar struct {
	XMLName  xml.Name `xml:"calendar"`
	Year     string   `xml:"year,attr"`
	Country  string   `xml:"country,attr"`
	Lang     string   `xml:"lang,attr"`
	Date     string   `xml:"date,attr"`
	Holidays *struct {
		Items   []xmlHoliday `xml:"holiday"`
		Unknown []xml.Name   `xml:",any"`
	} `xml:"holidays"`
	Days *struct {
		Items   []xmlDay   `xml:"day"`
		Unknown []xml.Name `xml:",any"`
	} `xml:"days"`
	UnknownAttrs []xml.Attr `xml:",any,attr"`
	Unknown      []xml.Name `xml:",any"`
}

func Hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func validateXMLShape(data []byte) error {
	allowed := map[string]string{"calendar": "year country lang date", "calendar/holidays": "", "calendar/holidays/holiday": "id title", "calendar/days": "", "calendar/days/day": "d t h f"}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	var stack []string
	seen := map[string]int{}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		switch token := token.(type) {
		case xml.StartElement:
			stack = append(stack, token.Name.Local)
			path := strings.Join(stack, "/")
			attrs, ok := allowed[path]
			if !ok || token.Name.Space != "" {
				return fmt.Errorf("unknown XML element %s", path)
			}
			seen[path]++
			if path != "calendar/days/day" && path != "calendar/holidays/holiday" && seen[path] > 1 {
				return fmt.Errorf("duplicate XML container %s", path)
			}
			seenAttrs := map[string]bool{}
			for _, attr := range token.Attr {
				if attr.Name.Space != "" || seenAttrs[attr.Name.Local] || !strings.Contains(" "+attrs+" ", " "+attr.Name.Local+" ") {
					return fmt.Errorf("unknown or duplicate XML attribute %s", attr.Name.Local)
				}
				seenAttrs[attr.Name.Local] = true
			}
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(bytes.TrimSpace(token)) != 0 {
				return fmt.Errorf("unexpected XML text")
			}
		case xml.Directive:
			return fmt.Errorf("XML directives are not supported")
		case xml.ProcInst:
			if token.Target != "xml" || len(stack) != 0 || seen["calendar"] != 0 {
				return fmt.Errorf("unsupported XML processing instruction")
			}
		}
	}
}

func monthDate(year int, value string) (string, error) {
	if len(value) != 5 || value[2] != '.' {
		return "", fmt.Errorf("invalid MM.DD date %q", value)
	}
	date := fmt.Sprintf("%04d-%s-%s", year, value[:2], value[3:])
	parsed, err := time.Parse("2006-01-02", date)
	if err != nil || parsed.Year() != year {
		return "", fmt.Errorf("invalid date %q for %d", value, year)
	}
	return date, nil
}

// Normalize expands the default five-day week only within an explicitly
// supplied source year. It does not establish that the source is verified.
func Normalize(data []byte, year int) (Calendar, error) {
	var result Calendar
	if year < 1 || year > 9999 || len(data) > MaxSourceBytes {
		return result, fmt.Errorf("invalid year or XML source exceeds size limit")
	}
	if err := validateXMLShape(data); err != nil {
		return result, err
	}
	var raw xmlCalendar
	decoder := xml.NewDecoder(bytes.NewReader(data))
	if err := decoder.Decode(&raw); err != nil {
		return result, fmt.Errorf("decode XML: %w", err)
	}
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return result, err
		}
		if text, ok := token.(xml.CharData); !ok || len(bytes.TrimSpace(text)) != 0 {
			return result, fmt.Errorf("unexpected content after calendar")
		}
	}
	parsedYear, err := ParseYear(raw.Year)
	if err != nil || parsedYear != year || (raw.Country != "" && raw.Country != "ru") || (raw.Lang != "" && raw.Lang != "ru") || raw.Holidays == nil || raw.Days == nil || len(raw.UnknownAttrs)+len(raw.Unknown)+len(raw.Holidays.Unknown)+len(raw.Days.Unknown) != 0 {
		return result, fmt.Errorf("unexpected calendar year, country, language or XML structure")
	}
	var sourceDate *string
	if raw.Date != "" {
		date, err := time.Parse("2006.01.02", raw.Date)
		if err != nil || date.Year() < 1 {
			return result, fmt.Errorf("invalid source date")
		}
		s := date.Format("2006-01-02")
		sourceDate = &s
	}
	holidayTitles := map[string]string{}
	for _, h := range raw.Holidays.Items {
		id, err := strconv.Atoi(h.ID)
		if err != nil || id < 1 || h.Title == "" || len(h.Unknown)+len(h.UnknownAttrs) != 0 {
			return result, fmt.Errorf("invalid holiday definition")
		}
		if _, exists := holidayTitles[h.ID]; exists {
			return result, fmt.Errorf("duplicate holiday %s", h.ID)
		}
		holidayTitles[h.ID] = h.Title
	}
	exceptions := map[string]Day{}
	for _, entry := range raw.Days.Items {
		date, err := monthDate(year, entry.Date)
		if err != nil {
			return result, err
		}
		if _, exists := exceptions[date]; exists {
			return result, fmt.Errorf("duplicate date %s", date)
		}
		if len(entry.Unknown)+len(entry.UnknownAttrs) != 0 {
			return result, fmt.Errorf("unknown day fields")
		}
		day := Day{Date: date}
		switch entry.Type {
		case "1":
			day.Type = "DAY_OFF"
		case "2":
			day.Type = "SHORTENED"
		case "3":
			day.Type = "WORKING"
		default:
			return result, fmt.Errorf("unknown day type %q", entry.Type)
		}
		if entry.Holiday != "" {
			title, ok := holidayTitles[entry.Holiday]
			if !ok {
				return result, fmt.Errorf("unknown holiday %s", entry.Holiday)
			}
			if entry.Type != "1" {
				return result, fmt.Errorf("working day cannot be a non-working holiday")
			}
			day.HolidayTitle = &title
			day.Type = "HOLIDAY"
		}
		if entry.From != "" {
			from, err := monthDate(year, entry.From)
			if err != nil {
				return result, err
			}
			if from == date || entry.Type != "1" {
				return result, fmt.Errorf("invalid transferred day")
			}
			day.TransferredFrom = &from
		}
		exceptions[date] = day
	}
	result = Calendar{Country: "RU", Schedule: "FIVE_DAY", Year: year, Status: "CANDIDATE", Source: Source{Name: "XMLCalendar", SourceDate: sourceDate, SHA256: Hash(data)}, Months: make([]Month, 12), Days: make([]Day, 0, 366)}
	for i := range result.Months {
		result.Months[i].Month = i + 1
	}
	for date := time.Date(year, 1, 1, 0, 0, 0, 0, time.UTC); date.Year() == year; date = date.AddDate(0, 0, 1) {
		text := date.Format("2006-01-02")
		day, exists := exceptions[text]
		if !exists {
			day = Day{Date: text, Type: "WORKING"}
			if date.Weekday() == time.Saturday || date.Weekday() == time.Sunday {
				day.Type = "DAY_OFF"
			}
		}
		month := &result.Months[int(date.Month())-1]
		if day.Type == "WORKING" || day.Type == "SHORTENED" {
			month.WorkingDays++
		}
		if day.Type == "SHORTENED" {
			month.ShortenedDays++
		}
		result.Days = append(result.Days, day)
	}
	canonical, _ := json.Marshal(struct {
		Version           int
		Country, Schedule string
		Year              int
		Months            []Month
		Days              []Day
	}{NormalizerVersion, result.Country, result.Schedule, year, result.Months, result.Days})
	result.Revision = "sha256:" + Hash(canonical)
	return result, nil
}
