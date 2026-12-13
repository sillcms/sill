package auth

import (
	"testing"
	"time"
)

func TestPasswordChangeDue(t *testing.T) {
	now := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	day := 24 * time.Hour
	tests := []struct {
		name      string
		changedAt *time.Time
		everyDays int
		wantDue   bool
		wantDays  int
	}{
		{"zero turns the reminder off", ago(400 * day), 0, false, 0},
		{"no password never reminds", nil, 30, false, 0},
		{"exactly the limit is not yet older", ago(30 * day), 30, false, 0},
		{"one minute past the limit is due", ago(30*day + time.Minute), 30, true, 30},
		{"well past the limit reports whole days", ago(45*day + 23*time.Hour), 30, true, 45},
		{"fresh password", ago(time.Hour), 30, false, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			due, days := PasswordChangeDue(tt.changedAt, tt.everyDays, now)
			if due != tt.wantDue || days != tt.wantDays {
				t.Fatalf("PasswordChangeDue = (%v, %d), want (%v, %d)", due, days, tt.wantDue, tt.wantDays)
			}
		})
	}
}
