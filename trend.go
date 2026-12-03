// Package trend builds trend series over database queries: counts, sums,
// averages, minimums and maximums per minute, hour, day, week, month or year,
// with every period of the range present and the empty ones filled in with
// zero. It's a port of flowframe/laravel-trend to Laravel Go.
//
//	orders, err := trend.Model[models.Order]().
//		Between(start, end).
//		PerMonth().
//		Count(ctx)
//
// Periods are UTC periods. Laravel Go's drivers store and read times in UTC,
// so the database groups rows by their UTC time, and Between converts its
// times to UTC too.
package trend

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"time"

	"go.laravel.com/db"
	"go.laravel.com/model"
)

// An Interval is the length of a trend's periods.
type Interval string

// The intervals a trend may group by.
const (
	Minute Interval = "minute"
	Hour   Interval = "hour"
	Day    Interval = "day"
	Week   Interval = "week"
	Month  Interval = "month"
	Year   Interval = "year"
)

// Errors a trend returns before it reaches the database.
var (
	ErrNoRange           = errors.New("trend: no range, call Between")
	ErrNoInterval        = errors.New("trend: no interval, call PerDay or another Per method")
	ErrInvalidInterval   = errors.New("trend: invalid interval")
	ErrInvalidColumn     = errors.New("trend: invalid column name")
	ErrInvalidAggregate  = errors.New("trend: invalid aggregate function")
	ErrUnsupportedDriver = errors.New("trend: unsupported database dialect")
)

// A Value is one period of a trend: its Date, formatted for the interval
// as the Laravel package does, and the Aggregate of its rows, which is zero
// for a period without rows.
type Value[V any] struct {
	Date      string `json:"date"`
	Aggregate V      `json:"aggregate"`
}

// Trend builds a trend over a query. Like [db.Query], every method returns
// a new Trend and leaves the receiver unchanged.
type Trend struct {
	query      *db.Query
	interval   Interval
	start, end time.Time
	ranged     bool
	dateColumn string
}

// Query starts a trend over q's rows. Constrain q as you like, such as with
// WhereEq; the trend replaces its select list and ordering:
//
//	paid := model.Query[models.Order]().WhereEq("status", "paid").Select()
//	revenue, err := trend.Query(paid).Between(start, end).PerDay().Sum[float64](ctx, "total")
func Query(q *db.Query) *Trend {
	return &Trend{query: q, dateColumn: "created_at"}
}

// Model starts a trend over every row of model T's table.
func Model[T any]() *Trend {
	return Query(model.Query[T]().Select())
}

func (t *Trend) clone() *Trend {
	c := *t

	return &c
}

// Between sets the range of the trend. Both ends are inclusive: the first
// period is the one start falls in, and the last is the one end falls in,
// while only the rows from start to end count.
func (t *Trend) Between(start, end time.Time) *Trend {
	c := t.clone()
	c.start, c.end, c.ranged = start.UTC(), end.UTC(), true

	return c
}

// Interval sets the length of the trend's periods.
func (t *Trend) Interval(interval Interval) *Trend {
	c := t.clone()
	c.interval = interval

	return c
}

// PerMinute groups the trend by minute, with dates such as "2026-12-03 14:05:00".
func (t *Trend) PerMinute() *Trend { return t.Interval(Minute) }

// PerHour groups the trend by hour, with dates such as "2026-12-03 14:00".
func (t *Trend) PerHour() *Trend { return t.Interval(Hour) }

// PerDay groups the trend by day, with dates such as "2026-12-03".
func (t *Trend) PerDay() *Trend { return t.Interval(Day) }

// PerWeek groups the trend by ISO week, which starts on Monday, with dates
// such as "2026-49": the ISO year and the week number.
func (t *Trend) PerWeek() *Trend { return t.Interval(Week) }

// PerMonth groups the trend by month, with dates such as "2026-12".
func (t *Trend) PerMonth() *Trend { return t.Interval(Month) }

// PerYear groups the trend by year, with dates such as "2026".
func (t *Trend) PerYear() *Trend { return t.Interval(Year) }

// DateColumn sets the column the trend groups by, created_at by default. It
// may name the table, as in "orders.paid_at".
func (t *Trend) DateColumn(column string) *Trend {
	c := t.clone()
	c.dateColumn = column

	return c
}

// Count counts the rows of each period.
func (t *Trend) Count(ctx context.Context) ([]Value[int64], error) {
	return t.Aggregate[int64](ctx, "*", "count")
}

// Sum sums column for each period, scanned as V, such as int64, float64 or
// numeric.Decimal.
func (t *Trend) Sum[V any](ctx context.Context, column string) ([]Value[V], error) {
	return t.Aggregate[V](ctx, column, "sum")
}

// Average averages column for each period. Scan it as a float64 or a
// numeric.Decimal, since an average of integers may have a fraction.
func (t *Trend) Average[V any](ctx context.Context, column string) ([]Value[V], error) {
	return t.Aggregate[V](ctx, column, "avg")
}

// Min reads the smallest value of column in each period.
func (t *Trend) Min[V any](ctx context.Context, column string) ([]Value[V], error) {
	return t.Aggregate[V](ctx, column, "min")
}

// Max reads the largest value of column in each period.
func (t *Trend) Max[V any](ctx context.Context, column string) ([]Value[V], error) {
	return t.Aggregate[V](ctx, column, "max")
}

// Aggregate applies function, one of count, sum, avg, min and max, to column
// for each period. Column "*" counts rows, and a column name counts the rows
// where it isn't NULL. A period without rows, or whose rows are all NULL,
// has the zero V.
func (t *Trend) Aggregate[V any](ctx context.Context, column, function string) ([]Value[V], error) {
	if !t.ranged {
		return nil, ErrNoRange
	}
	if _, ok := sqlFormats[t.interval]; !ok {
		if t.interval == "" {
			return nil, ErrNoInterval
		}
		return nil, fmt.Errorf("%w: %q", ErrInvalidInterval, t.interval)
	}
	if !aggregates[function] {
		return nil, fmt.Errorf("%w: %q", ErrInvalidAggregate, function)
	}
	if !identifier.MatchString(t.dateColumn) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidColumn, t.dateColumn)
	}
	if !identifier.MatchString(column) && (column != "*" || function != "count") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidColumn, column)
	}

	dialect, err := dialectOf(ctx, t.query)
	if err != nil {
		return nil, err
	}
	date, err := sqlDate(dialect, t.dateColumn, t.interval)
	if err != nil {
		return nil, err
	}
	aggregated := column
	if column != "*" {
		aggregated = dialect.Quote(column)
	}

	rows, err := t.query.
		Reselect().
		Reorder().
		SelectRaw(date+" as trend_date").
		SelectRaw(function+"("+aggregated+") as trend_aggregate").
		WhereBetween(t.dateColumn, t.start, t.end).
		GroupBy("trend_date").
		OrderBy("trend_date").
		Get[row[V]](ctx)
	if err != nil {
		return nil, err
	}

	found := make(map[string]V, len(rows))
	for _, r := range rows {
		if r.Aggregate != nil {
			found[r.Date] = *r.Aggregate
		}
	}

	values := []Value[V]{}
	for _, date := range t.dates() {
		values = append(values, Value[V]{Date: date, Aggregate: found[date]})
	}

	return values, nil
}

// row is a period the database read.
type row[V any] struct {
	Date      string `db:"trend_date"`
	Aggregate *V     `db:"trend_aggregate"`
}

var aggregates = map[string]bool{"count": true, "sum": true, "avg": true, "min": true, "max": true}

// identifier matches a column name, with or without its table's.
var identifier = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*(\.[A-Za-z_][A-Za-z0-9_]*)?$`)

// dialectOf returns the dialect of the connection q runs on with ctx: the
// one from q.On, or else ctx's. Compiling the query, without running it,
// hands the connection to the WhereGroupOn function.
func dialectOf(ctx context.Context, q *db.Query) (db.Dialect, error) {
	var dialect db.Dialect
	_, _, err := q.Reselect().WhereGroupOn(func(conn *db.DB, q *db.Query) *db.Query {
		dialect = conn.Dialect()
		return q
	}).ToSQL(ctx)

	return dialect, err
}

// sqlFormats are the formats each dialect's date function writes a period's
// date with, which match the dates that label returns.
var sqlFormats = map[Interval]struct{ sqlite, mysql, postgres string }{
	Minute: {"%Y-%m-%d %H:%M:00", "%Y-%m-%d %H:%i:00", "YYYY-MM-DD HH24:MI:00"},
	Hour:   {"%Y-%m-%d %H:00", "%Y-%m-%d %H:00", "YYYY-MM-DD HH24:00"},
	Day:    {"%Y-%m-%d", "%Y-%m-%d", "YYYY-MM-DD"},
	Week:   {"%G-%V", "%x-%v", "IYYY-IW"},
	Month:  {"%Y-%m", "%Y-%m", "YYYY-MM"},
	Year:   {"%Y", "%Y", "YYYY"},
}

// sqlDate returns the SQL that formats column as the date of its period.
func sqlDate(dialect db.Dialect, column string, interval Interval) (string, error) {
	formats := sqlFormats[interval]
	quoted := dialect.Quote(column)
	switch dialect {
	case db.SQLite:
		return "strftime('" + formats.sqlite + "', " + quoted + ")", nil
	case db.MySQL, db.MariaDB:
		return "date_format(" + quoted + ", '" + formats.mysql + "')", nil
	case db.Postgres:
		return "to_char(" + quoted + ", '" + formats.postgres + "')", nil
	}

	return "", fmt.Errorf("%w: %s", ErrUnsupportedDriver, dialect)
}

// dates returns the date of every period from the one start falls in to the
// one end falls in.
func (t *Trend) dates() []string {
	var dates []string
	for period := t.interval.truncate(t.start); !period.After(t.end); period = t.interval.next(period) {
		dates = append(dates, t.interval.label(period))
	}

	return dates
}

// truncate returns the start of the period that tm, a UTC time, falls in.
func (i Interval) truncate(tm time.Time) time.Time {
	y, m, d := tm.Date()
	switch i {
	case Minute:
		return time.Date(y, m, d, tm.Hour(), tm.Minute(), 0, 0, time.UTC)
	case Hour:
		return time.Date(y, m, d, tm.Hour(), 0, 0, 0, time.UTC)
	case Week:
		// Monday starts an ISO week.
		return time.Date(y, m, d-(int(tm.Weekday())+6)%7, 0, 0, 0, 0, time.UTC)
	case Month:
		return time.Date(y, m, 1, 0, 0, 0, 0, time.UTC)
	case Year:
		return time.Date(y, time.January, 1, 0, 0, 0, 0, time.UTC)
	}

	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// next returns the start of the period after the one that starts at tm.
func (i Interval) next(tm time.Time) time.Time {
	switch i {
	case Minute:
		return tm.Add(time.Minute)
	case Hour:
		return tm.Add(time.Hour)
	case Week:
		return tm.AddDate(0, 0, 7)
	case Month:
		return tm.AddDate(0, 1, 0)
	case Year:
		return tm.AddDate(1, 0, 0)
	}

	return tm.AddDate(0, 0, 1)
}

// label returns the date of the period that starts at tm.
func (i Interval) label(tm time.Time) string {
	switch i {
	case Minute:
		return tm.Format("2006-01-02 15:04:00")
	case Hour:
		return tm.Format("2006-01-02 15:00")
	case Week:
		year, week := tm.ISOWeek()
		return fmt.Sprintf("%04d-%02d", year, week)
	case Month:
		return tm.Format("2006-01")
	case Year:
		return tm.Format("2006")
	}

	return tm.Format("2006-01-02")
}
