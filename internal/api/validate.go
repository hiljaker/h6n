package api

import (
	"fmt"
	"strings"
	"time"
)

func validEmail(s string) bool {
	if len(s) < 3 || len(s) > 254 || !containsAt(s) || containsSpace(s) {
		return false
	}
	at := -1
	for i, r := range s {
		if r == '@' {
			at = i
			break
		}
	}
	if at <= 0 || at >= len(s)-3 {
		return false
	}
	domain := s[at+1:]
	dot := -1
	for i, r := range domain {
		if r == '.' {
			dot = i
		}
	}
	return dot > 0 && dot < len(domain)-1
}

func containsAt(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '@' {
			return true
		}
	}
	return false
}

func containsSpace(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == ' ' || s[i] == '\t' || s[i] == '\n' {
			return true
		}
	}
	return false
}

func validHHMM(s string) bool {
	if len(s) != 5 || s[2] != ':' {
		return false
	}
	for i, ch := range s {
		if i == 2 {
			continue
		}
		if ch < '0' || ch > '9' {
			return false
		}
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	return h <= 23 && m <= 59
}

func validTimezone(tz string) bool {
	if tz == "" || len(tz) > 64 {
		return false
	}
	_, err := time.LoadLocation(tz)
	return err == nil
}

func validateString(name, v string, min, max int) error {
	if len([]rune(v)) < min || len([]rune(v)) > max {
		return fmt.Errorf("%s must be between %d and %d characters", name, min, max)
	}
	return nil
}

func isHTTPURL(v string) bool {
	if len(v) < 8 || len(v) > 2048 {
		return false
	}
	return strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "http://")
}
