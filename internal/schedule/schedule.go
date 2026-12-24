// Package schedule resolves deterministic on-call rotations across layers,
// overrides, timezones, and DST boundaries.
package schedule

import (
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	_ "time/tzdata"
)

// User is the subset of a member needed to resolve on-call entries.
type User struct {
	ID    uuid.UUID `json:"user_id"`
	Email string    `json:"email"`
	Name  string    `json:"name"`
}

// Layer is one rotation layer. Layers are ordered by Position (0 first).
type Layer struct {
	ID           uuid.UUID
	Name         string
	Position     int
	Anchor       time.Time
	PeriodDays   int
	HandoverTime string // HH:MM in the schedule timezone
	Members      []User
}

// Override replaces normal rotation coverage for a bounded interval.
type Override struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	Email    string
	Name     string
	StartsAt time.Time
	EndsAt   time.Time
}

// Schedule is the full input to Resolve.
type Schedule struct {
	ID        uuid.UUID
	Name      string
	Timezone  string
	Layers    []Layer
	Overrides []Override
}

// Entry is one user returned as on call at an instant.
type Entry struct {
	UserID    uuid.UUID  `json:"user_id"`
	Email     string     `json:"email"`
	Name      string     `json:"name"`
	Source    string     `json:"source"` // override or layer
	LayerID   *uuid.UUID `json:"layer_id,omitempty"`
	LayerName *string    `json:"layer_name,omitempty"`
}

// ValidateHandover checks the HH:MM format.
func ValidateHandover(s string) error {
	if len(s) != 5 || s[2] != ':' {
		return errors.New("handover_time must be HH:MM")
	}
	for i, c := range s {
		if i == 2 {
			continue
		}
		if c < '0' || c > '9' {
			return errors.New("handover_time must be HH:MM")
		}
	}
	h := int(s[0]-'0')*10 + int(s[1]-'0')
	m := int(s[3]-'0')*10 + int(s[4]-'0')
	if h > 23 || m > 59 {
		return errors.New("handover_time must be a valid 24h time")
	}
	return nil
}

// Validate checks a layer definition.
func ValidateLayer(l Layer) error {
	if l.Name == "" {
		return errors.New("layer name is required")
	}
	if l.PeriodDays < 1 || l.PeriodDays > 366 {
		return errors.New("period_days must be between 1 and 366")
	}
	if err := ValidateHandover(l.HandoverTime); err != nil {
		return err
	}
	if len(l.Members) == 0 {
		return errors.New("at least one member is required")
	}
	seen := make(map[uuid.UUID]bool, len(l.Members))
	for _, m := range l.Members {
		if m.ID == uuid.Nil {
			return errors.New("member id is required")
		}
		if seen[m.ID] {
			return errors.New("a member can only appear once in a layer")
		}
		seen[m.ID] = true
	}
	return nil
}

// Resolve returns override entries first, then the active member of each layer in
// position order. The first entry is the primary on-call person.
func Resolve(s Schedule, at time.Time) ([]Entry, error) {
	loc, err := time.LoadLocation(s.Timezone)
	if err != nil {
		return nil, fmt.Errorf("invalid timezone %q: %w", s.Timezone, err)
	}
	at = at.UTC()
	entries := make([]Entry, 0, len(s.Overrides)+len(s.Layers))
	for _, o := range s.Overrides {
		if !at.Before(o.StartsAt) && at.Before(o.EndsAt) {
			entries = append(entries, Entry{
				UserID: o.UserID, Email: o.Email, Name: o.Name, Source: "override",
			})
		}
	}
	layers := append([]Layer(nil), s.Layers...)
	for i := 1; i < len(layers); i++ {
		for j := i; j > 0 && layers[j].Position < layers[j-1].Position; j-- {
			layers[j], layers[j-1] = layers[j-1], layers[j]
		}
	}
	for _, l := range layers {
		if len(l.Members) == 0 {
			continue
		}
		m, ok, err := memberAt(s.Timezone, loc, l, at)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		id := l.ID
		name := l.Name
		entries = append(entries, Entry{
			UserID: m.ID, Email: m.Email, Name: m.Name, Source: "layer",
			LayerID: &id, LayerName: &name,
		})
	}
	return entries, nil
}

// memberAt implements the civil-date rotation model: boundaries happen at
// handover_time local time every period_days calendar days starting on the
// local date of the anchor instant. The rotation cycles backwards and forwards.
func memberAt(tz string, loc *time.Location, l Layer, at time.Time) (User, bool, error) {
	h, m, err := parseHandover(l.HandoverTime)
	if err != nil {
		return User{}, false, err
	}
	anchorLocal := l.Anchor.In(loc)
	atLocal := at.In(loc)
	anchorDate := dateOnly(anchorLocal.Year(), anchorLocal.Month(), anchorLocal.Day())
	effective := dateOnly(atLocal.Year(), atLocal.Month(), atLocal.Day())
	handover := time.Date(atLocal.Year(), atLocal.Month(), atLocal.Day(), h, m, 0, 0, loc)
	if atLocal.Before(handover) {
		effective = effective.AddDate(0, 0, -1)
	}
	days := civilDays(effective) - civilDays(anchorDate)
	period := int64(l.PeriodDays)
	idx := floorDiv(days, period)
	pos := int(((idx % int64(len(l.Members))) + int64(len(l.Members))) % int64(len(l.Members)))
	return l.Members[pos], true, nil
}

func parseHandover(s string) (int, int, error) {
	if err := ValidateHandover(s); err != nil {
		return 0, 0, err
	}
	return int(s[0]-'0')*10 + int(s[1]-'0'), int(s[3]-'0')*10 + int(s[4]-'0'), nil
}

func dateOnly(y int, m time.Month, d int) time.Time {
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func civilDays(t time.Time) int64 { return t.Unix() / 86400 }

func floorDiv(a, b int64) int64 {
	q := a / b
	if a%b != 0 && (a < 0) != (b < 0) {
		q--
	}
	return q
}
