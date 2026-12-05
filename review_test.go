package trend_test

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"

	trend "github.com/orhan17/laravel-trend-go"
)

// The tests in this file cover the findings of a review of v0.1.0.

// threeDays creates an order on each of 2026-03-01, 03-02 and 03-03, and
// returns a trend per day over those days.
func threeDays(t *testing.T, ctx context.Context) func(q *db.Query) *trend.Trend {
	t.Helper()

	orders(t, ctx, "2026-03-01 10:00:00", "2026-03-02 10:00:00", "2026-03-03 10:00:00")

	return func(q *db.Query) *trend.Trend {
		return trend.Query(q).Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-03 23:59:59")).PerDay()
	}
}

// A limit or an offset would cut the grouped rows, so the trend would
// silently lose periods. The trend refuses such a query.
func TestLimitedQueriesAreRejected(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		days := threeDays(t, ctx)

		for name, q := range map[string]*db.Query{
			"limit":    db.Table("orders").OrderBy("id").Limit(1),
			"limit 0":  db.Table("orders").Limit(0),
			"offset":   db.Table("orders").Offset(1),
			"for page": db.Table("orders").ForPage(1, 10),
		} {
			got, err := days(q).Count(ctx)
			if !errors.Is(err, trend.ErrUnsupportedQuery) {
				t.Errorf("%s: got %v, %v, want ErrUnsupportedQuery", name, got, err)
			}
		}

		// An offset of zero skips nothing, so the query is a plain one.
		got, err := days(db.Table("orders").Offset(0)).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1), "2026-03-03", int64(1)))
	})
}

// A query grouped by another column would return one row per group and
// period, and the trend kept only one of them. The trend refuses it.
func TestGroupedQueriesAreRejected(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		days := threeDays(t, ctx)
		create(t, ctx, Order{Status: "refunded", CreatedAt: at(t, "2026-03-01 11:00:00")})

		for name, q := range map[string]*db.Query{
			"group by": db.Table("orders").GroupBy("status"),
			"having":   db.Table("orders").HavingRaw("count(*) > ?", 0),
		} {
			got, err := days(q).Count(ctx)
			if !errors.Is(err, trend.ErrUnsupportedQuery) {
				t.Errorf("%s: got %v, %v, want ErrUnsupportedQuery", name, got, err)
			}
		}

		// The conditions of a query are fine, however many there are.
		got, err := days(db.Table("orders").WhereEq("status", "paid").OrWhereEq("status", "refunded")).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(1), "2026-03-03", int64(1)))
	})
}

// The trend's select list and conditions would apply to the first query of
// a union only. A union fails with ErrUnsupportedQuery, and works once it's
// wrapped in a subquery.
func TestUnions(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		days := threeDays(t, ctx)
		create(t, ctx, Order{Status: "refunded", CreatedAt: at(t, "2026-03-01 11:00:00")})
		create(t, ctx, Order{Status: "pending", CreatedAt: at(t, "2026-03-02 11:00:00")})
		union := db.Table("orders").WhereEq("status", "paid").UnionAll(db.Table("orders").WhereEq("status", "refunded"))

		got, err := days(union).Count(ctx)
		if !errors.Is(err, trend.ErrUnsupportedQuery) {
			t.Fatalf("a union: got %v, %v, want ErrUnsupportedQuery", got, err)
		}

		got, err = days(db.TableSub(union, "orders")).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(1), "2026-03-03", int64(1)))
	})
}

// A DATE column holds "2026-03-01" on SQLite, which sorts before the
// "2026-03-01 00:00:00" that a time is written as, so the first day lost its
// rows.
func TestDateColumns(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		for _, day := range []string{"2026-02-28", "2026-03-01", "2026-03-02", "2026-03-03", "2026-03-04"} {
			due := date.Of(at(t, day+" 00:00:00"))
			create(t, ctx, Order{DueOn: &due, CreatedAt: at(t, "2026-01-01 00:00:00")})
		}
		due := trend.Model[Order]().DateColumn("due_on")

		got, err := due.Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-03 23:59:59")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1), "2026-03-03", int64(1)))

		got, err = due.Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-01 00:00:00")).PerMonth().Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03", int64(1)))

		// A date is its midnight, so a range from noon leaves out its day.
		got, err = due.Between(at(t, "2026-03-01 12:00:00"), at(t, "2026-03-03 00:00:00")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(0), "2026-03-02", int64(1), "2026-03-03", int64(1)))

		got, err = due.Between(at(t, "2026-03-01 00:00:01"), at(t, "2026-03-02 00:00:00")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(0), "2026-03-02", int64(1)))
	})
}

// A start on a whole minute or hour may also match a time written without
// its seconds, as hand-written SQL may write it on SQLite.
func TestTimesWithoutSecondsOnSQLite(t *testing.T) {
	ctx := newContext(t, databases(t)["sqlite"])
	for _, value := range []string{"2026-03-01 09:59", "2026-03-01 10:00", "2026-03-01 10:01"} {
		if err := db.Table("orders").Insert(ctx, db.Values{"created_at": value, "updated_at": value}); err != nil {
			t.Fatal(err)
		}
	}

	got, err := trend.Model[Order]().Between(at(t, "2026-03-01 10:00:00"), at(t, "2026-03-01 10:01:00")).PerMinute().Count(ctx)
	assertValues(t, got, err, v[int64]("2026-03-01 10:00:00", int64(1), "2026-03-01 10:01:00", int64(1)))

	got, err = trend.Model[Order]().Between(at(t, "2026-03-01 10:00:30"), at(t, "2026-03-01 10:01:00")).PerMinute().Count(ctx)
	assertValues(t, got, err, v[int64]("2026-03-01 10:00:00", int64(0), "2026-03-01 10:01:00", int64(1)))
}

// The number of periods is checked before the query runs, so a range from a
// request can't build millions of periods.
func TestTooManyPeriods(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-03-01 10:00:00")
		// A query on a missing table fails when it runs, which these trends
		// must not reach.
		missing := trend.Query(db.Table("missing"))

		// 10,001 minutes, one more than the default allows.
		_, err := missing.Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-07 22:40:00")).PerMinute().Count(ctx)
		if !errors.Is(err, trend.ErrTooManyPeriods) {
			t.Fatalf("10,001 minutes: err = %v, want ErrTooManyPeriods", err)
		}
		// 10,000 minutes are allowed.
		got, err := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-07 22:39:59")).PerMinute().Count(ctx)
		if err != nil || len(got) != trend.DefaultMaxPeriods || got[600] != (trend.Value[int64]{"2026-03-01 10:00:00", 1}) {
			t.Fatalf("10,000 minutes: %d periods, %v", len(got), err)
		}

		days := trend.Model[Order]().Between(at(t, "2026-03-01 10:00:00"), at(t, "2026-03-04 09:00:00")).PerDay()
		got, err = days.MaxPeriods(4).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(0), "2026-03-03", int64(0), "2026-03-04", int64(0)))
		if _, err := days.MaxPeriods(3).Count(ctx); !errors.Is(err, trend.ErrTooManyPeriods) {
			t.Fatalf("4 days at most 3: err = %v, want ErrTooManyPeriods", err)
		}
		// MaxPeriods leaves the trend it's called on unchanged, and a limit
		// below 1 is the default.
		for _, n := range []int{0, -1} {
			if _, err := days.MaxPeriods(3).MaxPeriods(n).Count(ctx); err != nil {
				t.Fatalf("MaxPeriods(%d): %v", n, err)
			}
		}
		limited := days.MaxPeriods(3)
		if _, err := limited.MaxPeriods(4).Count(ctx); err != nil {
			t.Fatalf("MaxPeriods(4): %v", err)
		}
		if _, err := limited.Count(ctx); !errors.Is(err, trend.ErrTooManyPeriods) {
			t.Fatalf("the trend MaxPeriods was called on changed: %v", err)
		}

		// A higher limit allows a longer range.
		got, err = trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-07 22:40:00")).PerMinute().MaxPeriods(10_001).Count(ctx)
		if err != nil || len(got) != 10_001 {
			t.Fatalf("10,001 minutes at most 10,001: %d periods, %v", len(got), err)
		}
	})
}

// A zero time, such as an empty date in a request parsed into a time.Time,
// is a mistake rather than the start of a range two thousand years long.
func TestZeroTimes(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		var zero time.Time
		for name, tr := range map[string]*trend.Trend{
			"zero start": trend.Model[Order]().Between(zero, at(t, "2026-03-01 00:00:00")),
			"zero end":   trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), zero),
		} {
			if got, err := tr.PerYear().MaxPeriods(1_000_000).Count(ctx); !errors.Is(err, trend.ErrZeroTime) {
				t.Errorf("%s: got %d periods, %v, want ErrZeroTime", name, len(got), err)
			}
		}
	})
}

// A range that ends before it starts is empty, even when both ends fall in
// one period.
func TestReversedRanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-03-01 08:00:00")

		for _, per := range []func(*trend.Trend) *trend.Trend{(*trend.Trend).PerMinute, (*trend.Trend).PerDay, (*trend.Trend).PerYear} {
			got, err := per(trend.Model[Order]().Between(at(t, "2026-03-01 12:00:30"), at(t, "2026-03-01 12:00:10"))).Count(ctx)
			assertValues(t, got, err, v[int64]())
			if got == nil {
				t.Fatal("an empty trend is nil, which encodes as null")
			}
		}
	})
}

func TestCountDistinct(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		create(t, ctx, Order{Status: "paid", Total: 3, CreatedAt: at(t, "2026-03-01 09:00:00")})
		create(t, ctx, Order{Status: "paid", Total: 5, CreatedAt: at(t, "2026-03-01 10:00:00")})
		create(t, ctx, Order{Status: "refunded", Total: 7, CreatedAt: at(t, "2026-03-01 11:00:00")})
		create(t, ctx, Order{Status: "paid", Total: 1, CreatedAt: at(t, "2026-03-02 11:00:00")})
		daily := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-03 23:59:59")).PerDay()

		got, err := daily.CountDistinct(ctx, "status")
		assertValues(t, got, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(1), "2026-03-03", int64(0)))

		got, err = daily.CountDistinct(ctx, "orders.status")
		assertValues(t, got, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(1), "2026-03-03", int64(0)))

		for _, column := range []string{"*", "", "distinct status", "status) from orders; --"} {
			if _, err := daily.CountDistinct(ctx, column); !errors.Is(err, trend.ErrInvalidColumn) {
				t.Errorf("CountDistinct(%q) = %v, want ErrInvalidColumn", column, err)
			}
		}
		if _, err := trend.Model[Order]().PerDay().CountDistinct(ctx, "status"); !errors.Is(err, trend.ErrNoRange) {
			t.Errorf("CountDistinct without a range = %v, want ErrNoRange", err)
		}

		// An expression is a column of a subquery.
		totals := db.TableSub(db.Table("orders").SelectRaw("*, total * 2 as doubled"), "orders")
		sums, err := trend.Query(totals).Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 23:59:59")).PerDay().Sum[int64](ctx, "doubled")
		assertValues(t, sums, err, v[int64]("2026-03-01", int64(30), "2026-03-02", int64(2)))
	})
}

// A date the database returns that isn't one of the range's periods means
// the database and the trend disagree about the periods, such as about the
// time zone, so the trend fails rather than leave the row out.
func TestUnexpectedDatesOnSQLite(t *testing.T) {
	ctx := newContext(t, databases(t)["sqlite"])
	// SQLite reads 02:00 at UTC+4 as 22:00 UTC the day before, while the
	// text sorts within 2026-03-01.
	if err := db.Table("orders").Insert(ctx, db.Values{"created_at": "2026-03-01 02:00:00+04:00", "updated_at": "2026-03-01 02:00:00"}); err != nil {
		t.Fatal(err)
	}

	got, err := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-01 23:59:59")).PerDay().Count(ctx)
	if !errors.Is(err, trend.ErrUnexpectedDate) {
		t.Fatalf("got %v, %v, want ErrUnexpectedDate", got, err)
	}
}

// A timestamptz column is formatted in the session's time zone, which a
// PostgreSQL URL may set, so its rows were labeled with the wrong day.
func TestTimestamptzInAnotherSessionTimeZone(t *testing.T) {
	url := os.Getenv("TRENDS_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("TRENDS_TEST_POSTGRES_URL isn't set")
	}
	ctx := newContext(t, url+"&timezone=Asia/Baku")
	for _, statement := range []string{
		"create table events (id bigserial primary key, happened_at timestamptz not null, logged_at timestamp not null, due_on date not null)",
		// 22:00 UTC is 02:00 the next day in Baku.
		"insert into events (happened_at, logged_at, due_on) values ('2026-03-01 22:00:00+00', '2026-03-01 22:00:00', '2026-03-01')",
		"insert into events (happened_at, logged_at, due_on) values ('2026-03-02 23:59:59.999999+00', '2026-03-02 23:59:59.999999', '2026-03-02')",
		// The epoch of the last microsecond of 9999 isn't exact as a float.
		"insert into events (happened_at, logged_at, due_on) values ('9999-12-31 23:59:59.999999+00', '9999-12-31 23:59:59.999999', '9999-12-31')",
	} {
		if _, err := db.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}

	for _, column := range []string{"happened_at", "logged_at", "due_on"} {
		daily := trend.Query(db.Table("events")).DateColumn(column).Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-03 23:59:59")).PerDay()
		got, err := daily.Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1), "2026-03-03", int64(0)))

		got, err = daily.PerHour().Between(at(t, "2026-03-01 22:00:00"), at(t, "2026-03-01 22:59:59")).Count(ctx)
		if column == "due_on" {
			assertValues(t, got, err, v[int64]("2026-03-01 22:00", int64(0)))
		} else {
			assertValues(t, got, err, v[int64]("2026-03-01 22:00", int64(1)))
		}

		got, err = daily.Between(at(t, "9999-12-31 00:00:00"), at(t, "9999-12-31 23:59:59").Add(999999*time.Microsecond)).Count(ctx)
		assertValues(t, got, err, v[int64]("9999-12-31", int64(1)))
	}
}
