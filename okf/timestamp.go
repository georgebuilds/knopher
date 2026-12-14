package okf

import (
	"fmt"
	"strings"
	"time"
)

// ParseTimestamp parses an OKF v0.3 RFC 3339 timestamp:
// either a full RFC 3339 date-time WITH timezone offset (Z or ±HH:MM),
// or a date-only YYYY-MM-DD (interpreted as start of that day in UTC).
func ParseTimestamp(raw string) (time.Time, bool, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return time.Time{}, false, fmt.Errorf("empty timestamp")
	}

	// Date-only form: exactly YYYY-MM-DD (10 chars).
	if len(s) == 10 && s[4] == '-' && s[7] == '-' {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return time.Time{}, false, fmt.Errorf("invalid date %q: %w", raw, err)
		}
		return t.UTC(), true, nil
	}

	// RFC 3339 date-time: allow 'T', 't', or single space separator per RFC 3339 §5.6,
	// and require an explicit offset ('Z', 'z', '+HH:MM', '-HH:MM').
	if len(s) < 20 {
		return time.Time{}, false, fmt.Errorf("invalid RFC 3339 timestamp %q", raw)
	}
	norm := s
	if norm[10] == 't' || norm[10] == ' ' {
		norm = norm[:10] + "T" + norm[11:]
	}
	if strings.HasSuffix(norm, "z") {
		norm = norm[:len(norm)-1] + "Z"
	}

	t, err := time.Parse(time.RFC3339Nano, norm)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("invalid RFC 3339 timestamp %q: %w", raw, err)
	}
	return t.UTC(), false, nil
}

// ParseDateOnly validates an exact ISO 8601 YYYY-MM-DD date string (e.g. for log.md headings).
func ParseDateOnly(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if len(s) != 10 || s[4] != '-' || s[7] != '-' {
		return time.Time{}, false
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}, false
	}
	return t.UTC(), true
}
