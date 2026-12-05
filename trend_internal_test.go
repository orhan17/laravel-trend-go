package trend

import (
	"errors"
	"testing"
	"time"

	"go.laravel.com/db"
)

// The PostgreSQL and MySQL tests need servers, so the SQL of each dialect,
// MariaDB's included, is checked here too.
func TestSQLDate(t *testing.T) {
	tests := []struct {
		dialect  db.Dialect
		interval Interval
		want     string
	}{
		{db.SQLite, Minute, `strftime('%Y-%m-%d %H:%M:00', "orders"."created_at")`},
		{db.SQLite, Week, `strftime('%G-%V', "orders"."created_at")`},
		{db.MySQL, Hour, "date_format(`orders`.`created_at`, '%Y-%m-%d %H:00')"},
		{db.MariaDB, Week, "date_format(`orders`.`created_at`, '%x-%v')"},
		{db.Postgres, Week, `to_char(to_timestamp(floor(extract(epoch from "orders"."created_at"))) at time zone 'UTC', 'IYYY-IW')`},
		{db.Postgres, Year, `to_char(to_timestamp(floor(extract(epoch from "orders"."created_at"))) at time zone 'UTC', 'YYYY')`},
	}
	for _, test := range tests {
		got, err := sqlDate(test.dialect, "orders.created_at", test.interval)
		if err != nil || got != test.want {
			t.Errorf("sqlDate(%s, %s) = %s, %v, want %s", test.dialect, test.interval, got, err, test.want)
		}
	}

	if _, err := sqlDate(db.Dialect(0), "created_at", Day); !errors.Is(err, ErrUnsupportedDriver) {
		t.Errorf("sqlDate of an unknown dialect = %v, want ErrUnsupportedDriver", err)
	}
}

// count must agree with the periods that dates builds.
func TestCountMatchesDates(t *testing.T) {
	starts := []time.Time{
		time.Date(2024, 2, 28, 23, 59, 30, 0, time.UTC),
		time.Date(2025, 12, 31, 23, 0, 0, 0, time.UTC),
		time.Date(2026, 1, 31, 0, 0, 0, 1, time.UTC),
		time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), // a Sunday
		time.Date(2026, 3, 2, 12, 30, 0, 0, time.UTC),
	}
	lengths := []time.Duration{0, time.Second, 59 * time.Second, time.Hour + time.Minute, 23 * time.Hour, 6 * 24 * time.Hour, 8 * 24 * time.Hour, 40 * 24 * time.Hour, 400 * 24 * time.Hour, 800 * 24 * time.Hour}
	for interval := range sqlFormats {
		for _, start := range starts {
			for _, length := range lengths {
				if interval == Minute && length > 40*24*time.Hour {
					continue
				}
				tr := &Trend{interval: interval, start: start, end: start.Add(length)}
				if got, want := interval.count(tr.start, tr.end), int64(len(tr.dates())); got != want {
					t.Errorf("%s from %s for %s: count = %d, want %d", interval, start, length, got, want)
				}
			}
		}
		if got := interval.count(starts[1], starts[0]); got != 0 {
			t.Errorf("%s of a reversed range: count = %d, want 0", interval, got)
		}
	}

	// From the zero time, without building the periods.
	zero, end := time.Time{}, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for interval, want := range map[Interval]int64{Year: 2026, Month: 2025*12 + 1, Day: 739616 + 1, Minute: 739616*24*60 + 1} {
		if got := interval.count(zero, end); got != want {
			t.Errorf("%s from the zero time: count = %d, want %d", interval, got, want)
		}
	}
}

func TestSQLiteStart(t *testing.T) {
	tests := []struct {
		start time.Time
		want  any
	}{
		{time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), "2026-03-01"},
		{time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC), "2026-03-01 10:00"},
		{time.Date(2026, 3, 1, 0, 30, 0, 0, time.UTC), "2026-03-01 00:30"},
		{time.Date(2026, 3, 1, 0, 0, 15, 0, time.UTC), "2026-03-01 00:00:15"},
		{time.Date(2026, 3, 1, 10, 0, 0, 500, time.UTC), time.Date(2026, 3, 1, 10, 0, 0, 500, time.UTC)},
	}
	for _, test := range tests {
		if got := sqliteStart(test.start); got != test.want {
			t.Errorf("sqliteStart(%s) = %v, want %v", test.start, got, test.want)
		}
	}
}
