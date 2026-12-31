package api

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

type cronSchedule struct {
	interval time.Duration // non-zero for @every X
	minute   [60]bool
	hour     [24]bool
	dom      [32]bool // 1..31
	month    [13]bool // 1..12
	dow      [7]bool  // 0..6 (Sunday=0)
	domWild  bool
	dowWild  bool
}

// ValidateCronExpr validates standard 5-field cron expressions and common @macros.
func ValidateCronExpr(expr string) error {
	_, err := parseCronExpr(expr)
	return err
}

// NextCronRun returns the next execution time strictly after `after` (rounded up to the next minute for 5-field cron).
func NextCronRun(expr string, after time.Time) (time.Time, error) {
	sched, err := parseCronExpr(expr)
	if err != nil {
		return time.Time{}, err
	}
	if sched.interval > 0 {
		return after.Add(sched.interval), nil
	}

	// Start searching from the beginning of the next minute.
	t := after.Truncate(time.Minute).Add(time.Minute)
	limit := t.AddDate(4, 0, 0)
	for !t.After(limit) {
		if !sched.month[int(t.Month())] {
			t = time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !sched.matchDay(t) {
			t = time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, t.Location())
			continue
		}
		if !sched.hour[t.Hour()] {
			t = time.Date(t.Year(), t.Month(), t.Day(), t.Hour()+1, 0, 0, 0, t.Location())
			continue
		}
		if !sched.minute[t.Minute()] {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, errors.New("no valid next run time found within 4 years")
}

func (c *cronSchedule) matchDay(t time.Time) bool {
	domMatch := c.dom[t.Day()]
	dowMatch := c.dow[int(t.Weekday())]
	if c.domWild && c.dowWild {
		return true
	}
	if c.domWild {
		return dowMatch
	}
	if c.dowWild {
		return domMatch
	}
	return domMatch || dowMatch
}

func parseCronExpr(raw string) (*cronSchedule, error) {
	expr := strings.TrimSpace(raw)
	if expr == "" {
		return nil, errors.New("cron expression cannot be empty")
	}
	if strings.HasPrefix(expr, "@") {
		low := strings.ToLower(expr)
		if strings.HasPrefix(low, "@every ") {
			durStr := strings.TrimSpace(expr[len("@every "):])
			d, err := time.ParseDuration(durStr)
			if err != nil || d < time.Minute {
				return nil, errors.New("@every duration must be valid and at least 1m (e.g. @every 5m)")
			}
			return &cronSchedule{interval: d}, nil
		}
		switch low {
		case "@hourly":
			expr = "0 * * * *"
		case "@daily", "@midnight":
			expr = "0 0 * * *"
		case "@weekly":
			expr = "0 0 * * 0"
		case "@monthly":
			expr = "0 0 1 * *"
		default:
			return nil, fmt.Errorf("unsupported cron macro %q", raw)
		}
	}

	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return nil, errors.New("cron expression must have 5 fields (minute hour day month weekday) or a macro (@hourly/@daily/@every 5m)")
	}

	sched := &cronSchedule{
		domWild: fields[2] == "*",
		dowWild: fields[4] == "*",
	}
	if err := parseCronField(fields[0], 0, 59, sched.minute[:], false); err != nil {
		return nil, fmt.Errorf("invalid minute field: %w", err)
	}
	if err := parseCronField(fields[1], 0, 23, sched.hour[:], false); err != nil {
		return nil, fmt.Errorf("invalid hour field: %w", err)
	}
	if err := parseCronField(fields[2], 1, 31, sched.dom[:], false); err != nil {
		return nil, fmt.Errorf("invalid day-of-month field: %w", err)
	}
	if err := parseCronField(fields[3], 1, 12, sched.month[:], false); err != nil {
		return nil, fmt.Errorf("invalid month field: %w", err)
	}
	if err := parseCronField(fields[4], 0, 6, sched.dow[:], true); err != nil {
		return nil, fmt.Errorf("invalid day-of-week field: %w", err)
	}
	return sched, nil
}

func parseCronField(field string, minVal, maxVal int, dst []bool, allowSevenAsZero bool) error {
	for _, part := range strings.Split(field, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			return errors.New("empty list item")
		}
		step := 1
		rangePart := part
		if strings.Contains(part, "/") {
			pieces := strings.Split(part, "/")
			if len(pieces) != 2 {
				return fmt.Errorf("invalid step syntax %q", part)
			}
			rangePart = pieces[0]
			s, err := strconv.Atoi(pieces[1])
			if err != nil || s <= 0 {
				return fmt.Errorf("invalid step value %q", pieces[1])
			}
			step = s
		}

		var start, end int
		if rangePart == "*" || rangePart == "" {
			start, end = minVal, maxVal
		} else if strings.Contains(rangePart, "-") {
			bounds := strings.Split(rangePart, "-")
			if len(bounds) != 2 {
				return fmt.Errorf("invalid range %q", rangePart)
			}
			a, err := strconv.Atoi(bounds[0])
			if err != nil {
				return fmt.Errorf("invalid number %q", bounds[0])
			}
			b, err := strconv.Atoi(bounds[1])
			if err != nil {
				return fmt.Errorf("invalid number %q", bounds[1])
			}
			if allowSevenAsZero && a == 7 {
				a = 0
			}
			if allowSevenAsZero && b == 7 {
				b = 6
			}
			if a < minVal || b > maxVal || a > b {
				return fmt.Errorf("range %d-%d out of bounds (%d..%d)", a, b, minVal, maxVal)
			}
			start, end = a, b
		} else {
			v, err := strconv.Atoi(rangePart)
			if err != nil {
				return fmt.Errorf("invalid number %q", rangePart)
			}
			if allowSevenAsZero && v == 7 {
				v = 0
			}
			if v < minVal || v > maxVal {
				return fmt.Errorf("value %d out of bounds (%d..%d)", v, minVal, maxVal)
			}
			start = v
			if strings.Contains(part, "/") {
				end = maxVal
			} else {
				end = v
			}
		}

		for v := start; v <= end; v += step {
			dst[v] = true
		}
	}
	return nil
}
