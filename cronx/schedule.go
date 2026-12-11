package cronx

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronSchedule interface {
	next(time.Time) time.Time
}

type everySchedule struct{ interval time.Duration }

func (s everySchedule) next(now time.Time) time.Time { return now.Add(s.interval) }

type fieldSchedule struct {
	minute, hour, dom, month, dow uint64
	domStar, dowStar              bool
}

func (s *fieldSchedule) next(now time.Time) time.Time {
	loc := now.Location()
	t := now.Truncate(time.Minute).Add(time.Minute)
	for day := 0; day < 366*5; day++ {
		if s.dayMatches(t) {
			startHour := 0
			if day == 0 {
				startHour = t.Hour()
			}
			for hour := startHour; hour < 24; hour++ {
				if !bitSet(s.hour, hour) {
					continue
				}
				startMinute := 0
				if day == 0 && hour == t.Hour() {
					startMinute = t.Minute()
				}
				for minute := startMinute; minute < 60; minute++ {
					if bitSet(s.minute, minute) {
						return time.Date(t.Year(), t.Month(), t.Day(), hour, minute, 0, 0, loc)
					}
				}
			}
		}
		t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
	}
	return time.Time{}
}

func (s *fieldSchedule) dayMatches(t time.Time) bool {
	if !bitSet(s.month, int(t.Month())) {
		return false
	}
	dom := bitSet(s.dom, t.Day())
	dow := bitSet(s.dow, int(t.Weekday()))
	switch {
	case s.domStar && s.dowStar:
		return true
	case s.domStar:
		return dow
	case s.dowStar:
		return dom
	default:
		return dom || dow
	}
}

func bitSet(bits uint64, value int) bool { return bits&(1<<uint(value)) != 0 }

var monthNames = map[string]int{
	"jan": 1, "january": 1, "feb": 2, "february": 2,
	"mar": 3, "march": 3, "apr": 4, "april": 4,
	"may": 5, "jun": 6, "june": 6, "jul": 7, "july": 7,
	"aug": 8, "august": 8, "sep": 9, "september": 9,
	"oct": 10, "october": 10, "nov": 11, "november": 11,
	"dec": 12, "december": 12,
}

var weekdayNames = map[string]int{
	"sun": 0, "sunday": 0, "mon": 1, "monday": 1,
	"tue": 2, "tuesday": 2, "wed": 3, "wednesday": 3,
	"thu": 4, "thursday": 4, "fri": 5, "friday": 5,
	"sat": 6, "saturday": 6,
}

func parseSchedule(spec string) (cronSchedule, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty cron spec")
	}
	if strings.HasPrefix(spec, "@") {
		return parseDescriptor(spec)
	}
	fields := strings.Fields(spec)
	if len(fields) != 5 {
		return nil, fmt.Errorf("expected 5 fields, got %d", len(fields))
	}
	minute, _, err := parseField(fields[0], 0, 59, nil, false)
	if err != nil {
		return nil, fmt.Errorf("minute: %w", err)
	}
	hour, _, err := parseField(fields[1], 0, 23, nil, false)
	if err != nil {
		return nil, fmt.Errorf("hour: %w", err)
	}
	dom, domStar, err := parseField(fields[2], 1, 31, nil, false)
	if err != nil {
		return nil, fmt.Errorf("day of month: %w", err)
	}
	month, _, err := parseField(fields[3], 1, 12, monthNames, false)
	if err != nil {
		return nil, fmt.Errorf("month: %w", err)
	}
	dow, dowStar, err := parseField(fields[4], 0, 7, weekdayNames, true)
	if err != nil {
		return nil, fmt.Errorf("day of week: %w", err)
	}
	return &fieldSchedule{minute: minute, hour: hour, dom: dom, month: month, dow: dow,
		domStar: domStar, dowStar: dowStar}, nil
}

func parseDescriptor(spec string) (cronSchedule, error) {
	lower := strings.ToLower(spec)
	switch {
	case strings.HasPrefix(lower, "@every"):
		raw := strings.TrimSpace(spec[len("@every"):])
		duration, err := time.ParseDuration(raw)
		if err != nil || duration <= 0 {
			return nil, fmt.Errorf("invalid @every duration %q", raw)
		}
		return everySchedule{interval: duration}, nil
	}
	var standard string
	switch lower {
	case "@yearly", "@annually":
		standard = "0 0 1 1 *"
	case "@monthly":
		standard = "0 0 1 * *"
	case "@weekly":
		standard = "0 0 * * 0"
	case "@daily", "@midnight":
		standard = "0 0 * * *"
	case "@hourly":
		standard = "0 * * * *"
	default:
		return nil, fmt.Errorf("unknown descriptor %q", spec)
	}
	return parseSchedule(standard)
}

func parseField(field string, min, max int, names map[string]int, sundaySeven bool) (uint64, bool, error) {
	field = strings.TrimSpace(field)
	if field == "" {
		return 0, false, fmt.Errorf("empty field")
	}
	star := field == "*" || field == "?"
	var bits uint64
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return 0, false, fmt.Errorf("empty list item")
		}
		base, stepText, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			parsed, err := strconv.Atoi(strings.TrimSpace(stepText))
			if err != nil || parsed <= 0 {
				return 0, false, fmt.Errorf("invalid step %q", stepText)
			}
			step = parsed
		}
		var start, end int
		switch {
		case base == "*" || base == "?":
			start, end = min, max
		case strings.Contains(base, "-"):
			left, right, _ := strings.Cut(base, "-")
			var err error
			start, err = parseValue(left, names)
			if err != nil {
				return 0, false, err
			}
			end, err = parseValue(right, names)
			if err != nil {
				return 0, false, err
			}
		default:
			value, err := parseValue(base, names)
			if err != nil {
				return 0, false, err
			}
			start = value
			if hasStep {
				end = max
			} else {
				end = value
			}
		}
		if start < min || start > max || end < min || end > max {
			return 0, false, fmt.Errorf("value out of range %d-%d", min, max)
		}
		if start <= end {
			for value := start; value <= end; value += step {
				bits |= 1 << uint(normalizeWeekday(value, sundaySeven))
			}
		} else {
			for value := start; value <= max; value += step {
				bits |= 1 << uint(normalizeWeekday(value, sundaySeven))
			}
			for value := min; value <= end; value += step {
				bits |= 1 << uint(normalizeWeekday(value, sundaySeven))
			}
		}
	}
	return bits, star, nil
}

func parseValue(raw string, names map[string]int) (int, error) {
	raw = strings.TrimSpace(raw)
	if names != nil {
		if value, ok := names[strings.ToLower(raw)]; ok {
			return value, nil
		}
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", raw)
	}
	return value, nil
}

func normalizeWeekday(value int, sundaySeven bool) int {
	if sundaySeven && value == 7 {
		return 0
	}
	return value
}
