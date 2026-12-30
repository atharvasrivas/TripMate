package providers

import (
	"testing"
	"time"
)

func TestCheckOpeningHours(t *testing.T) {
	// Saturday 2027-01-16
	arrival := time.Date(2027, 1, 16, 16, 30, 0, 0, time.UTC)

	tests := []struct {
		name              string
		raw               string
		arrival           time.Time
		stay              time.Duration
		delay             time.Duration
		wantParsed        bool
		wantClosedClosing bool
		wantBeforeDep     bool
	}{
		{
			name:              "open for entire stay",
			raw:               "Mo-Su 09:00-20:00",
			arrival:           arrival,
			stay:              90 * time.Minute,
			delay:             0,
			wantParsed:        true,
			wantClosedClosing: false,
		},
		{
			name:              "rain buffer pushes departure past closing",
			raw:               "Mo-Su 09:00-18:00",
			arrival:           arrival, // 16:30 + 20m delay = 16:50; + 90m stay = 18:20 > 18:00
			stay:              90 * time.Minute,
			delay:             20 * time.Minute,
			wantParsed:        true,
			wantClosedClosing: true,
			wantBeforeDep:     true,
		},
		{
			name:              "already closed at buffered arrival",
			raw:               "Mo-Su 09:00-16:00",
			arrival:           arrival,
			stay:              60 * time.Minute,
			delay:             10 * time.Minute,
			wantParsed:        true,
			wantClosedClosing: true,
		},
		{
			name:              "24/7 always open",
			raw:               "24/7",
			arrival:           arrival,
			stay:              2 * time.Hour,
			delay:             30 * time.Minute,
			wantParsed:        true,
			wantClosedClosing: false,
		},
		{
			name:              "explicitly off",
			raw:               "off",
			arrival:           arrival,
			stay:              60 * time.Minute,
			wantParsed:        true,
			wantClosedClosing: true,
		},
		{
			name:              "empty metadata does not falsely flag closed",
			raw:               "",
			arrival:           arrival,
			stay:              60 * time.Minute,
			wantParsed:        false,
			wantClosedClosing: false,
		},
		{
			name:              "unparseable metadata does not falsely flag closed",
			raw:               "by appointment only",
			arrival:           arrival,
			stay:              60 * time.Minute,
			wantParsed:        false,
			wantClosedClosing: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := CheckOpeningHours(tc.raw, tc.arrival, tc.stay, tc.delay)
			if got.Parsed != tc.wantParsed {
				t.Errorf("Parsed = %v, want %v (reason=%q)", got.Parsed, tc.wantParsed, got.Reason)
			}
			if got.ClosedOrClosing != tc.wantClosedClosing {
				t.Errorf("ClosedOrClosing = %v, want %v (reason=%q)", got.ClosedOrClosing, tc.wantClosedClosing, got.Reason)
			}
			if got.ClosesBeforeDeparture != tc.wantBeforeDep {
				t.Errorf("ClosesBeforeDeparture = %v, want %v (reason=%q)", got.ClosesBeforeDeparture, tc.wantBeforeDep, got.Reason)
			}
		})
	}
}
