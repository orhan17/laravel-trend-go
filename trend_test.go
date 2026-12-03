package trend_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
	"go.laravel.com/numeric"

	trend "github.com/orhan17/laravel-trend-go"
)

func TestCountPerDayFillsMissingDays(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx,
			"2026-02-28 23:59:59", // before the range
			"2026-03-01 00:00:00", // the first second of the range
			"2026-03-01 12:00:00",
			"2026-03-03 08:30:00",
			"2026-03-05 23:59:59", // the last second of the range
			"2026-03-06 00:00:00", // after the range
		)

		got, err := trend.Model[Order]().
			Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-05 23:59:59")).
			PerDay().
			Count(ctx)

		assertValues(t, got, err, v[int64](
			"2026-03-01", int64(2),
			"2026-03-02", int64(0),
			"2026-03-03", int64(1),
			"2026-03-04", int64(0),
			"2026-03-05", int64(1),
		))
	})
}

func TestEveryInterval(t *testing.T) {
	tests := []struct {
		name       string
		per        func(*trend.Trend) *trend.Trend
		start, end string
		rows       []string
		want       []trend.Value[int64]
	}{
		{
			name:  "minute",
			per:   (*trend.Trend).PerMinute,
			start: "2026-03-01 10:00:30", end: "2026-03-01 10:03:10",
			rows: []string{"2026-03-01 10:00:30", "2026-03-01 10:00:59", "2026-03-01 10:02:00", "2026-03-01 10:03:10", "2026-03-01 10:03:11"},
			want: v[int64]("2026-03-01 10:00:00", int64(2), "2026-03-01 10:01:00", int64(0), "2026-03-01 10:02:00", int64(1), "2026-03-01 10:03:00", int64(1)),
		},
		{
			name:  "hour",
			per:   (*trend.Trend).PerHour,
			start: "2026-03-01 22:15:00", end: "2026-03-02 01:00:00",
			rows: []string{"2026-03-01 22:15:00", "2026-03-01 22:59:59", "2026-03-02 00:00:00", "2026-03-02 01:00:00", "2026-03-02 01:00:01"},
			want: v[int64]("2026-03-01 22:00", int64(2), "2026-03-01 23:00", int64(0), "2026-03-02 00:00", int64(1), "2026-03-02 01:00", int64(1)),
		},
		{
			// 2026-03-01 is a Sunday, so the range starts in week 9 and
			// Monday 2026-03-02 starts week 10.
			name:  "week",
			per:   (*trend.Trend).PerWeek,
			start: "2026-03-01 00:00:00", end: "2026-03-23 00:00:00",
			rows: []string{"2026-03-01 23:59:59", "2026-03-02 00:00:00", "2026-03-08 23:59:59", "2026-03-23 00:00:00", "2026-03-23 00:00:01"},
			want: v[int64]("2026-09", int64(1), "2026-10", int64(2), "2026-11", int64(0), "2026-12", int64(0), "2026-13", int64(1)),
		},
		{
			name:  "month",
			per:   (*trend.Trend).PerMonth,
			start: "2026-01-31 00:00:00", end: "2026-04-30 23:59:59",
			rows: []string{"2026-01-30 23:59:59", "2026-01-31 00:00:00", "2026-03-31 23:59:59", "2026-04-01 00:00:00", "2026-05-01 00:00:00"},
			want: v[int64]("2026-01", int64(1), "2026-02", int64(0), "2026-03", int64(1), "2026-04", int64(1)),
		},
		{
			name:  "year",
			per:   (*trend.Trend).PerYear,
			start: "2024-06-01 00:00:00", end: "2026-01-01 00:00:00",
			rows: []string{"2024-05-31 23:59:59", "2024-06-01 00:00:00", "2024-12-31 23:59:59", "2026-01-01 00:00:00", "2026-01-01 00:00:01"},
			want: v[int64]("2024", int64(2), "2025", int64(0), "2026", int64(1)),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			eachDatabase(t, func(t *testing.T, ctx context.Context) {
				orders(t, ctx, test.rows...)

				got, err := test.per(trend.Model[Order]().Between(at(t, test.start), at(t, test.end))).Count(ctx)

				assertValues(t, got, err, test.want)
			})
		})
	}
}

func TestWeeksAreISOWeeks(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		// 2020 has 53 ISO weeks, and its last one ends on Sunday 2021-01-03.
		// Monday 2024-12-30 starts week 1 of 2025.
		orders(t, ctx, "2020-12-31 12:00:00", "2021-01-03 23:59:59", "2021-01-04 00:00:00", "2024-12-29 23:59:59", "2024-12-30 00:00:00", "2025-01-01 00:00:00")

		got, err := trend.Model[Order]().Between(at(t, "2020-12-28 00:00:00"), at(t, "2021-01-10 00:00:00")).PerWeek().Count(ctx)
		assertValues(t, got, err, v[int64]("2020-53", int64(2), "2021-01", int64(1)))

		got, err = trend.Model[Order]().Between(at(t, "2024-12-29 00:00:00"), at(t, "2025-01-05 23:59:59")).PerWeek().Count(ctx)
		assertValues(t, got, err, v[int64]("2024-52", int64(1), "2025-01", int64(2)))
	})
}

func TestLeapDay(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2024-02-28 12:00:00", "2024-02-29 00:00:00", "2024-02-29 23:59:59", "2024-03-01 00:00:00")

		got, err := trend.Model[Order]().Between(at(t, "2024-02-28 00:00:00"), at(t, "2024-03-01 23:59:59")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2024-02-28", int64(1), "2024-02-29", int64(2), "2024-03-01", int64(1)))

		got, err = trend.Model[Order]().Between(at(t, "2024-01-31 00:00:00"), at(t, "2024-03-31 00:00:00")).PerMonth().Count(ctx)
		assertValues(t, got, err, v[int64]("2024-01", int64(0), "2024-02", int64(3), "2024-03", int64(1)))
	})
}

func TestYearChange(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2025-12-31 23:00:00", "2025-12-31 23:59:59", "2026-01-01 00:00:00")

		got, err := trend.Model[Order]().Between(at(t, "2025-12-30 00:00:00"), at(t, "2026-01-02 00:00:00")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2025-12-30", int64(0), "2025-12-31", int64(2), "2026-01-01", int64(1), "2026-01-02", int64(0)))

		got, err = trend.Model[Order]().Between(at(t, "2025-12-31 22:30:00"), at(t, "2026-01-01 00:30:00")).PerHour().Count(ctx)
		assertValues(t, got, err, v[int64]("2025-12-31 22:00", int64(0), "2025-12-31 23:00", int64(2), "2026-01-01 00:00", int64(1)))

		got, err = trend.Model[Order]().Between(at(t, "2025-12-31 23:59:00"), at(t, "2026-01-01 00:00:59")).PerMinute().Count(ctx)
		assertValues(t, got, err, v[int64]("2025-12-31 23:59:00", int64(1), "2026-01-01 00:00:00", int64(1)))
	})
}

func TestAggregates(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		weight := func(w float64) *float64 { return &w }
		create(t, ctx, Order{Total: 10, Weight: weight(1.5), CreatedAt: at(t, "2026-03-01 09:00:00")})
		create(t, ctx, Order{Total: 30, Weight: weight(2.5), Limit: 9, CreatedAt: at(t, "2026-03-01 18:00:00")})
		create(t, ctx, Order{Total: 5, CreatedAt: at(t, "2026-03-01 20:00:00")})
		create(t, ctx, Order{Total: 7, CreatedAt: at(t, "2026-03-03 09:00:00")})
		daily := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-03 23:59:59")).PerDay()

		sum, err := daily.Sum[int64](ctx, "total")
		assertValues(t, sum, err, v[int64]("2026-03-01", int64(45), "2026-03-02", int64(0), "2026-03-03", int64(7)))

		average, err := daily.Average[float64](ctx, "total")
		assertValues(t, average, err, v[float64]("2026-03-01", 15.0, "2026-03-02", 0.0, "2026-03-03", 7.0))

		minimum, err := daily.Min[int64](ctx, "total")
		assertValues(t, minimum, err, v[int64]("2026-03-01", int64(5), "2026-03-02", int64(0), "2026-03-03", int64(7)))

		maximum, err := daily.Max[int64](ctx, "total")
		assertValues(t, maximum, err, v[int64]("2026-03-01", int64(30), "2026-03-02", int64(0), "2026-03-03", int64(7)))

		// A column counts the rows where it isn't NULL, and a period whose
		// values are all NULL has a zero sum.
		counted, err := daily.Aggregate[int64](ctx, "weight", "count")
		assertValues(t, counted, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(0), "2026-03-03", int64(0)))

		weights, err := daily.Sum[float64](ctx, "orders.weight")
		assertValues(t, weights, err, v[float64]("2026-03-01", 4.0, "2026-03-02", 0.0, "2026-03-03", 0.0))

		decimals, err := daily.Sum[numeric.Decimal](ctx, "total")
		if err != nil {
			t.Fatal(err)
		}
		if len(decimals) != 3 || decimals[0].Aggregate.String() != "45" || decimals[1].Aggregate.String() != "0" || decimals[2].Aggregate.String() != "7" {
			t.Fatalf("decimal sums = %v", decimals)
		}

		limits, err := daily.Max[int64](ctx, "limit")
		assertValues(t, limits, err, v[int64]("2026-03-01", int64(9), "2026-03-02", int64(0), "2026-03-03", int64(0)))
	})
}

func TestQueryConstraintsAndDateColumn(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		paid := func(tm string) *time.Time { p := at(t, tm); return &p }
		create(t, ctx, Order{Status: "paid", CreatedAt: at(t, "2026-02-27 10:00:00"), PaidAt: paid("2026-03-01 10:00:00")})
		create(t, ctx, Order{Status: "paid", CreatedAt: at(t, "2026-03-02 10:00:00"), PaidAt: paid("2026-03-02 11:00:00")})
		create(t, ctx, Order{Status: "refunded", CreatedAt: at(t, "2026-03-01 10:00:00"), PaidAt: paid("2026-03-01 12:00:00")})
		create(t, ctx, Order{Status: "pending", CreatedAt: at(t, "2026-03-01 10:00:00")})

		days := func(tr *trend.Trend) *trend.Trend {
			return tr.Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 23:59:59")).PerDay()
		}

		got, err := days(trend.Model[Order]()).DateColumn("paid_at").Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(2), "2026-03-02", int64(1)))

		got, err = days(trend.Query(model.Query[Order]().WhereEq("status", "paid").OrderByDesc("id").Select())).DateColumn("orders.paid_at").Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1)))

		got, err = days(trend.Query(db.Table("orders").Select("id", "status").WhereNe("status", "pending"))).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1)))
	})
}

func TestBetweenConvertsToUTC(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		baku := time.FixedZone("Baku", 4*60*60)
		orders(t, ctx, "2025-12-31 19:59:59", "2025-12-31 20:00:00", "2026-01-01 03:00:00", "2026-01-01 03:00:01")

		// Midnight in Baku is 20:00 UTC the day before, so the range starts
		// on 2025-12-31 and leaves out the order a second earlier. It ends at
		// 03:00 UTC, which leaves out the order a second later.
		got, err := trend.Model[Order]().
			Between(time.Date(2026, 1, 1, 0, 0, 0, 0, baku), time.Date(2026, 1, 1, 7, 0, 0, 0, baku)).
			PerDay().
			Count(ctx)
		assertValues(t, got, err, v[int64]("2025-12-31", int64(1), "2026-01-01", int64(1)))
	})
}

func TestEmptyRanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-03-01 10:00:00")

		// A range of one instant has the one period it falls in.
		got, err := trend.Model[Order]().Between(at(t, "2026-03-01 10:00:00"), at(t, "2026-03-01 10:00:00")).PerMonth().Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03", int64(1)))

		got, err = trend.Model[Order]().Between(at(t, "2026-03-02 00:00:00"), at(t, "2026-03-01 00:00:00")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]())
		if got == nil {
			t.Fatal("an empty trend is nil, which encodes as null")
		}

		got, err = trend.Model[Order]().Between(at(t, "2027-01-01 00:00:00"), at(t, "2027-01-02 00:00:00")).PerDay().Count(ctx)
		assertValues(t, got, err, v[int64]("2027-01-01", int64(0), "2027-01-02", int64(0)))
	})
}

func TestTrendsAreImmutable(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-03-01 10:00:00", "2026-03-02 10:00:00")

		base := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 23:59:59"))
		daily := base.PerDay()
		monthly := base.PerMonth()
		byPaid := daily.DateColumn("paid_at")
		narrow := daily.Between(at(t, "2026-03-02 00:00:00"), at(t, "2026-03-02 23:59:59"))

		got, err := daily.Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1), "2026-03-02", int64(1)))
		got, err = monthly.Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03", int64(2)))
		got, err = byPaid.Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(0), "2026-03-02", int64(0)))
		got, err = narrow.Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-02", int64(1)))
		if _, err := base.Count(ctx); !errors.Is(err, trend.ErrNoInterval) {
			t.Fatalf("base.Count = %v, want ErrNoInterval", err)
		}
	})
}

func TestInterval(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-03-01 10:00:00")
		base := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-01 23:59:59"))

		got, err := base.Interval(trend.Day).Count(ctx)
		assertValues(t, got, err, v[int64]("2026-03-01", int64(1)))

		got, err = base.PerDay().Interval(trend.Year).Count(ctx)
		assertValues(t, got, err, v[int64]("2026", int64(1)))
	})
}

func TestErrors(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		ranged := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 00:00:00"))
		tests := []struct {
			name string
			run  func() error
			want error
		}{
			{"no range", func() error { _, err := trend.Model[Order]().PerDay().Count(ctx); return err }, trend.ErrNoRange},
			{"no interval", func() error { _, err := ranged.Count(ctx); return err }, trend.ErrNoInterval},
			{"unknown interval", func() error { _, err := ranged.Interval("fortnight").Count(ctx); return err }, trend.ErrInvalidInterval},
			{"unknown aggregate", func() error { _, err := ranged.PerDay().Aggregate[int64](ctx, "total", "stddev"); return err }, trend.ErrInvalidAggregate},
			{"aggregate in capitals", func() error { _, err := ranged.PerDay().Aggregate[int64](ctx, "total", "SUM"); return err }, trend.ErrInvalidAggregate},
			{"injected aggregate", func() error {
				_, err := ranged.PerDay().Aggregate[int64](ctx, "total", "sum(total)), (select 1")
				return err
			}, trend.ErrInvalidAggregate},
			{"injected column", func() error { _, err := ranged.PerDay().Sum[int64](ctx, "total) from orders; --"); return err }, trend.ErrInvalidColumn},
			{"quoted column", func() error { _, err := ranged.PerDay().Sum[int64](ctx, `"total"`); return err }, trend.ErrInvalidColumn},
			{"empty column", func() error { _, err := ranged.PerDay().Max[int64](ctx, ""); return err }, trend.ErrInvalidColumn},
			{"three parts", func() error { _, err := ranged.PerDay().Min[int64](ctx, "public.orders.total"); return err }, trend.ErrInvalidColumn},
			{"leading digit", func() error { _, err := ranged.PerDay().Average[float64](ctx, "1total"); return err }, trend.ErrInvalidColumn},
			{"sum of every column", func() error { _, err := ranged.PerDay().Sum[int64](ctx, "*"); return err }, trend.ErrInvalidColumn},
			{"injected date column", func() error {
				_, err := ranged.PerDay().DateColumn("created_at, 1) --").Count(ctx)
				return err
			}, trend.ErrInvalidColumn},
			{"empty date column", func() error { _, err := ranged.PerDay().DateColumn("").Count(ctx); return err }, trend.ErrInvalidColumn},
		}
		for _, test := range tests {
			if err := test.run(); !errors.Is(err, test.want) {
				t.Errorf("%s: err = %v, want %v", test.name, err, test.want)
			}
		}

		// An unknown column is a valid name, which the database rejects.
		if _, err := ranged.PerDay().Sum[int64](ctx, "missing"); err == nil {
			t.Error("a sum of a missing column succeeded")
		}
		// A query that fails to build fails the trend.
		broken := db.Table("orders").Where("total", "between", 1)
		if _, err := trend.Query(broken).Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 00:00:00")).PerDay().Count(ctx); err == nil {
			t.Error("a trend over a broken query succeeded")
		}
	})
}

func TestNullablePointerAggregate(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		create(t, ctx, Order{Total: 4, CreatedAt: at(t, "2026-03-01 10:00:00")})

		got, err := trend.Model[Order]().Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 00:00:00")).PerDay().Max[*int64](ctx, "total")
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 2 || got[0].Date != "2026-03-01" || got[0].Aggregate == nil || *got[0].Aggregate != 4 || got[1].Date != "2026-03-02" || got[1].Aggregate != nil {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestValuesEncodeAsTheLaravelPackageDoes(t *testing.T) {
	encoded, err := json.Marshal(v[int64]("2026-03", int64(2)))
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != `[{"date":"2026-03","aggregate":2}]` {
		t.Fatalf("encoded %s", encoded)
	}
}

func TestLongRanges(t *testing.T) {
	eachDatabase(t, func(t *testing.T, ctx context.Context) {
		orders(t, ctx, "2026-01-01 00:00:00", "2026-12-31 23:59:59")

		got, err := trend.Model[Order]().Between(at(t, "2026-01-01 00:00:00"), at(t, "2026-12-31 23:59:59")).PerDay().Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 365 || got[0] != (trend.Value[int64]{"2026-01-01", 1}) || got[364] != (trend.Value[int64]{"2026-12-31", 1}) {
			t.Fatalf("got %d days, first %v, last %v", len(got), got[0], got[len(got)-1])
		}

		got, err = trend.Model[Order]().Between(at(t, "2026-01-01 00:00:00"), at(t, "2026-12-31 23:59:59")).PerWeek().Count(ctx)
		if err != nil {
			t.Fatal(err)
		}
		// Thursday 2026-01-01 is in week 1, and Thursday 2026-12-31 in week 53.
		if len(got) != 53 || got[0] != (trend.Value[int64]{"2026-01", 1}) || got[52] != (trend.Value[int64]{"2026-53", 1}) {
			t.Fatalf("got %d weeks, first %v, last %v", len(got), got[0], got[len(got)-1])
		}
	})
}

// A query that runs on another connection with On is grouped with the SQL of
// that connection's database, not of the context's.
func TestQueryOnAnotherConnection(t *testing.T) {
	url := os.Getenv("TRENDS_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("TRENDS_TEST_POSTGRES_URL isn't set")
	}
	ctx := newContext(t, "sqlite:"+filepath.Join(t.TempDir(), "database.sqlite"))
	postgres := newContext(t, url)
	orders(t, postgres, "2026-03-02 10:00:00")

	got, err := trend.Query(db.Table("orders").On(db.From(postgres))).Between(at(t, "2026-03-01 00:00:00"), at(t, "2026-03-02 23:59:59")).PerDay().Count(ctx)
	assertValues(t, got, err, v[int64]("2026-03-01", int64(0), "2026-03-02", int64(1)))
}
