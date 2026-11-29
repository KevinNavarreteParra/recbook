package cli

import (
	"database/sql"
	"testing"
	"time"
)

func TestCrawlPlan(t *testing.T) {
	now := time.Date(2026, 11, 29, 2, 0, 0, 0, time.UTC)
	ago := func(days int) sql.NullTime { return sql.NullTime{Time: now.AddDate(0, 0, -days), Valid: true} }
	never := sql.NullTime{}
	// Last week's crawl started a few seconds later in the night than this
	// one: a week to the night, but not quite a week.
	lastWeek := sql.NullTime{Time: now.AddDate(0, 0, -7).Add(30 * time.Second), Valid: true}
	const week, quarter = 7 * 24 * time.Hour, 90 * 24 * time.Hour
	tests := []struct {
		name              string
		last, lastFull    sql.NullTime
		wantDue, wantFull bool
	}{
		{"never crawled", never, never, true, true},
		{"crawled this week", ago(3), ago(3), false, false},
		{"due, full one recent", ago(8), ago(30), true, false},
		{"due, full one old", ago(8), ago(91), true, true},
		{"due, never full", ago(8), never, true, true},
		{"full one old, but not due", ago(2), ago(200), false, false},
		{"a week to the night", lastWeek, ago(30), true, false},
		{"last night", ago(1), never, false, false},
		{"six days ago", ago(6), never, false, false},
	}
	for _, tt := range tests {
		due, full := crawlPlan(tt.last, tt.lastFull, week, quarter, now)
		if due != tt.wantDue || full != tt.wantFull {
			t.Errorf("%s: due %v, full %v; want %v, %v", tt.name, due, full, tt.wantDue, tt.wantFull)
		}
	}
}
