package schedule

import (
	"math/rand"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestValidateHandover(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		in   string
		ok   bool
	}{
		{"midnight", "00:00", true},
		{"latest", "23:59", true},
		{"morning", "09:30", true},
		{"missing colon", "0930", false},
		{"hour out of range", "24:00", false},
		{"minute out of range", "12:60", false},
		{"negative", "-1:00", false},
		{"letters", "ab:cd", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if err := ValidateHandover(tt.in); (err == nil) != tt.ok {
				t.Fatalf("ValidateHandover(%q) error = %v, want ok=%v", tt.in, err, tt.ok)
			}
		})
	}
}

func layer(anchor time.Time, period int, handover string, ids ...uuid.UUID) Layer {
	ms := make([]User, 0, len(ids))
	for _, id := range ids {
		ms = append(ms, User{ID: id, Email: id.String() + "@example.test", Name: "user"})
	}
	return Layer{ID: uuid.New(), Name: "primary", Position: 0, Anchor: anchor, PeriodDays: period, HandoverTime: handover, Members: ms}
}

func TestResolveRotationAndDST(t *testing.T) {
	t.Parallel()
	loc, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := uuid.New(), uuid.New(), uuid.New()
	// Anchor Monday 2026-03-23 09:00 CET, weekly handovers at 09:00 local time.
	anchor := time.Date(2026, 3, 23, 9, 0, 0, 0, loc)
	s := Schedule{Timezone: "Europe/Berlin", Layers: []Layer{layer(anchor, 7, "09:00", a, b, c)}}
	at := func(y int, m time.Month, d, hh, mm int) time.Time { return time.Date(y, m, d, hh, mm, 0, 0, loc) }
	tests := []struct {
		name string
		at   time.Time
		want uuid.UUID
	}{
		{"start of first rotation", at(2026, 3, 23, 9, 0), a},
		{"just before first handover", at(2026, 3, 23, 8, 59), c},
		{"inside first week before DST", at(2026, 3, 28, 12, 0), a},
		{"after DST skip still first week", at(2026, 3, 29, 12, 0), a},
		{"second rotation after DST starts", at(2026, 3, 30, 9, 0), b},
		{"third rotation", at(2026, 4, 6, 9, 0), c},
		{"wraps to first", at(2026, 4, 13, 9, 0), a},
		{"late in a DST day", at(2026, 10, 25, 23, 0), a},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			entries, err := Resolve(s, tt.at)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 {
				t.Fatalf("got %d entries, want 1", len(entries))
			}
			if entries[0].UserID != tt.want {
				t.Fatalf("at %s on-call = %s, want %s", tt.at, entries[0].UserID, tt.want)
			}
		})
	}
}

func TestResolveTimezoneIndependentInstant(t *testing.T) {
	t.Parallel()
	loc, _ := time.LoadLocation("America/New_York")
	a, b := uuid.New(), uuid.New()
	anchor := time.Date(2026, 1, 5, 9, 0, 0, 0, loc)
	s := Schedule{Timezone: "America/New_York", Layers: []Layer{layer(anchor, 1, "09:00", a, b)}}
	instant := time.Date(2026, 1, 5, 14, 0, 0, 0, time.UTC) // 09:00 EST
	e1, err := Resolve(s, instant)
	if err != nil {
		t.Fatal(err)
	}
	// Same instant represented in Tokyo must resolve identically.
	tokyo, _ := time.LoadLocation("Asia/Tokyo")
	e2, err := Resolve(s, instant.In(tokyo))
	if err != nil {
		t.Fatal(err)
	}
	if e1[0].UserID != e2[0].UserID {
		t.Fatalf("timezone representation changed on-call: %s vs %s", e1[0].UserID, e2[0].UserID)
	}
}

func TestResolveOverridesAndLayers(t *testing.T) {
	t.Parallel()
	anchor := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	layer1 := layer(anchor, 1, "09:00", uuid.New(), uuid.New())
	layer2 := layer(anchor, 7, "09:00", uuid.New())
	layer2.ID = uuid.New()
	layer2.Name = "backup"
	layer2.Position = 1
	override := Override{ID: uuid.New(), UserID: uuid.New(), Email: "override@example.test", Name: "override", StartsAt: anchor.Add(-time.Hour), EndsAt: anchor.Add(time.Hour)}
	s := Schedule{Timezone: "UTC", Layers: []Layer{layer2, layer1}, Overrides: []Override{override}}
	entries, err := Resolve(s, anchor)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want 3", len(entries))
	}
	if entries[0].Source != "override" {
		t.Fatalf("override must be primary, got %+v", entries[0])
	}
	if entries[1].LayerName == nil || *entries[1].LayerName != "primary" {
		t.Fatalf("layers must be ordered by position, got %+v", entries[1])
	}
	// Override is half-open: at EndsAt it no longer applies.
	after, err := Resolve(s, override.EndsAt)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range after {
		if e.Source == "override" {
			t.Fatalf("override must not apply at ends_at")
		}
	}
}

func TestResolveRandomizedDeterministic(t *testing.T) {
	t.Parallel()
	rng := rand.New(rand.NewSource(42))
	zones := []string{"UTC", "Europe/Berlin", "America/New_York", "Asia/Jakarta", "Australia/Sydney"}
	for i := 0; i < 250; i++ {
		tz := zones[rng.Intn(len(zones))]
		loc, err := time.LoadLocation(tz)
		if err != nil {
			t.Fatal(err)
		}
		anchor := time.Date(2025+rng.Intn(3), time.Month(1+rng.Intn(12)), 1+rng.Intn(28), rng.Intn(24), rng.Intn(60), 0, 0, loc)
		members := make([]uuid.UUID, 1+rng.Intn(5))
		for j := range members {
			members[j] = uuid.New()
		}
		s := Schedule{Timezone: tz, Layers: []Layer{layer(anchor, 1+rng.Intn(21), "09:00", members...)}}
		at := anchor.Add(time.Duration(rng.Intn(1000)-500) * time.Hour)
		e1, err := Resolve(s, at)
		if err != nil {
			t.Fatalf("case %d: %v", i, err)
		}
		e2, err := Resolve(s, at)
		if err != nil || e1[0].UserID != e2[0].UserID {
			t.Fatalf("case %d: resolve is not deterministic", i)
		}
		found := false
		for _, m := range members {
			if m == e1[0].UserID {
				found = true
			}
		}
		if !found {
			t.Fatalf("case %d: resolved unknown member", i)
		}
		next := at.Add(time.Duration(1+rng.Intn(72)) * time.Hour)
		if _, err := Resolve(s, next); err != nil {
			t.Fatalf("case %d: resolve next: %v", i, err)
		}
	}
}
