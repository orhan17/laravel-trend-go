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
// times to UTC too. On PostgreSQL, a timestamptz column is grouped by its UTC
// time whatever the session's time zone.
//
// A trend builds at most [DefaultMaxPeriods] periods unless
// [Trend.MaxPeriods] allows more, so a range from a request can't make it
// build millions of them.
package trend

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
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

// DefaultMaxPeriods is the most periods a trend builds unless
// [Trend.MaxPeriods] sets another limit: a year per hour, or about a week
// per minute.
const DefaultMaxPeriods = 10_000

// Errors a trend returns before it reaches the database, and
// [ErrUnexpectedDate], which it returns after.
var (
	ErrNoRange           = errors.New("trend: no range, call Between")
	ErrZeroTime          = errors.New("trend: the range starts or ends at the zero time")
	ErrTooManyPeriods    = errors.New("trend: the range has too many periods")
	ErrNoInterval        = errors.New("trend: no interval, call PerDay or another Per method")
	ErrInvalidInterval   = errors.New("trend: invalid interval")
	ErrInvalidColumn     = errors.New("trend: invalid column name")
	ErrInvalidAggregate  = errors.New("trend: invalid aggregate function")
	ErrUnsupportedDriver = errors.New("trend: unsupported database dialect")
	// ErrUnsupportedQuery is the error of a trend over a query with a
	// limit, an offset, a group by, a having clause, a union or a lock,
	// which grouping its rows by period would change.
	ErrUnsupportedQuery = errors.New("trend: unsupported query")
	// ErrUnexpectedDate is the error of a trend whose database returned a
	// date that isn't one of the range's periods, which means the database
	// grouped the rows by another time zone than UTC.
	ErrUnexpectedDate = errors.New("trend: the database returned a date outside the range's periods")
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
	// maxPeriods is the most periods the trend builds, or 0 for
	// DefaultMaxPeriods.
	maxPeriods int
}

// Query starts a trend over q's rows. Constrain q with conditions and
// joins, such as WhereEq; the trend replaces its select list and ordering:
//
//	paid := model.Query[models.Order]().WhereEq("status", "paid").Select()
//	revenue, err := trend.Query(paid).Between(start, end).PerDay().Sum[float64](ctx, "total")
//
// A query with a limit, an offset, a group by, a having clause, a union or
// a lock fails with [ErrUnsupportedQuery], since grouping it by period
// would change what it reads. Wrap such a query in a subquery to trend the
// rows it reads, as in db.TableSub(q, "orders"). A lock does nothing on
// SQLite, so there it's left as it is.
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
// while only the rows from start to end count. A range whose end is before
// its start has no periods, and one that starts or ends at the zero time
// fails with [ErrZeroTime].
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

// MaxPeriods sets the most periods the trend builds, [DefaultMaxPeriods]
// by default. A trend whose range has more fails with [ErrTooManyPeriods]
// before it queries the database. A limit below 1 restores the default.
func (t *Trend) MaxPeriods(n int) *Trend {
	c := t.clone()
	c.maxPeriods = max(n, 0)

	return c
}

// Count counts the rows of each period.
func (t *Trend) Count(ctx context.Context) ([]Value[int64], error) {
	return t.Aggregate[int64](ctx, "*", "count")
}

// CountDistinct counts the distinct values of column in each period, such
// as the users who ordered each day, leaving out NULL.
func (t *Trend) CountDistinct(ctx context.Context, column string) ([]Value[int64], error) {
	if !identifier.MatchString(column) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidColumn, column)
	}

	return t.aggregate[int64](ctx, column, "count(distinct %s)")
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
	if !aggregates[function] {
		return nil, fmt.Errorf("%w: %q", ErrInvalidAggregate, function)
	}
	if !identifier.MatchString(column) && (column != "*" || function != "count") {
		return nil, fmt.Errorf("%w: %q", ErrInvalidColumn, column)
	}

	return t.aggregate[V](ctx, column, function+"(%s)")
}

// aggregate runs the trend with format, an aggregate's SQL with %s in place
// of column, which the callers checked.
func (t *Trend) aggregate[V any](ctx context.Context, column, format string) ([]Value[V], error) {
	if !t.ranged {
		return nil, ErrNoRange
	}
	if t.start.IsZero() || t.end.IsZero() {
		return nil, ErrZeroTime
	}
	if _, ok := sqlFormats[t.interval]; !ok {
		if t.interval == "" {
			return nil, ErrNoInterval
		}
		return nil, fmt.Errorf("%w: %q", ErrInvalidInterval, t.interval)
	}
	if !identifier.MatchString(t.dateColumn) {
		return nil, fmt.Errorf("%w: %q", ErrInvalidColumn, t.dateColumn)
	}
	limit := t.maxPeriods
	if limit == 0 {
		limit = DefaultMaxPeriods
	}
	if n := t.interval.count(t.start, t.end); n > int64(limit) {
		return nil, fmt.Errorf("%w: %d periods of a %s, at most %d", ErrTooManyPeriods, n, t.interval, limit)
	}

	dialect, err := inspect(ctx, t.query)
	if err != nil {
		return nil, err
	}
	if t.start.After(t.end) {
		return []Value[V]{}, nil
	}
	date, err := sqlDate(dialect, t.dateColumn, t.interval)
	if err != nil {
		return nil, err
	}
	aggregated := column
	if column != "*" {
		aggregated = dialect.Quote(column)
	}
	q := t.query.
		Reselect().
		Reorder().
		SelectRaw(date + " as trend_date").
		SelectRaw(fmt.Sprintf(format, aggregated) + " as trend_aggregate")
	switch midnight := Day.truncate(t.start); {
	case dialect == db.SQLite:
		q = q.WhereBetween(t.dateColumn, sqliteStart(t.start), t.end)
	case midnight.Equal(t.start):
		q = q.WhereBetween(t.dateColumn, t.start, t.end)
	default:
		// PostgreSQL compares a date column with a date, to which it
		// truncates the start, so the rows of a date column on the day
		// the range starts would count, though their midnight is before
		// the start. Leaving out that midnight, which is before the start
		// for every type of column, leaves them out.
		q = q.WhereBetween(t.dateColumn, t.start, t.end).WhereNe(t.dateColumn, midnight)
	}

	rows, err := q.GroupBy("trend_date").OrderBy("trend_date").Get[row[V]](ctx)
	if err != nil {
		return nil, err
	}

	dates := t.dates()
	values := make([]Value[V], len(dates))
	index := make(map[string]int, len(dates))
	for i, date := range dates {
		values[i].Date = date
		index[date] = i
	}
	for _, r := range rows {
		i, ok := index[r.Date]
		if !ok {
			return nil, fmt.Errorf("%w: %q, check that the database groups times in UTC", ErrUnexpectedDate, r.Date)
		}
		if r.Aggregate != nil {
			values[i].Aggregate = *r.Aggregate
		}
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

// probe is the condition inspect adds last to a query, so that what its SQL
// has after it is what the query does after its conditions.
const probe = "laravel_trend_probe"

// inspect returns the dialect of the connection q runs on with ctx: the
// one from q.On, or else ctx's. It fails with ErrUnsupportedQuery when q
// groups, filters groups, limits, skips or locks its rows, or has a union:
// the SQL of every one of those follows the query's conditions, while the
// order by that would too is the trend's to replace.
func inspect(ctx context.Context, q *db.Query) (db.Dialect, error) {
	dialect, sql, err := compile(ctx, q.Reselect().Reorder())
	if err != nil {
		return dialect, err
	}
	// The probe ends the where clause, followed by the parentheses that
	// close its group.
	if i := strings.LastIndex(sql, probe); i < 0 || strings.TrimLeft(sql[i+len(probe):], ")") != "" {
		return dialect, fmt.Errorf("%w: a trend can't group a query with a limit, an offset, a group by, a having clause, a union or a lock by period; wrap it with db.TableSub to trend the rows it reads", ErrUnsupportedQuery)
	}

	return dialect, nil
}

// compile returns the dialect of the connection q runs on with ctx and the
// SQL of q with the probe as its last condition. Compiling the query,
// without running it, hands the connection to the WhereGroupOn function.
func compile(ctx context.Context, q *db.Query) (db.Dialect, string, error) {
	var dialect db.Dialect
	sql, _, err := q.WhereGroupOn(func(conn *db.DB, q *db.Query) *db.Query {
		dialect = conn.Dialect()
		return q.WhereRaw(probe)
	}).ToSQL(ctx)

	return dialect, sql, err
}

// sqliteStart returns the lower bound of a range from start on SQLite,
// which compares times as text. Laravel Go writes a time as
// "2026-03-01 10:00:00", but a date column holds "2026-03-01" and
// hand-written SQL may write "2026-03-01 10:00", which sort before the time
// they mean. So a start on a whole minute leaves out its zero seconds, and
// one at midnight its time as well.
func sqliteStart(start time.Time) any {
	if start.Nanosecond() != 0 {
		return start
	}
	text := strings.TrimSuffix(start.Format(time.DateTime), ":00")

	return strings.TrimSuffix(text, " 00:00")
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
//
// PostgreSQL formats a timestamptz in the session's time zone, which a URL
// may set to another than UTC. The epoch of a timestamptz is its instant,
// and the epoch of a timestamp or a date reads it as UTC, so formatting the
// epoch's UTC time groups each of them by its UTC time. Rounding the epoch
// down to the second keeps it exact, which its fraction might not be.
func sqlDate(dialect db.Dialect, column string, interval Interval) (string, error) {
	formats := sqlFormats[interval]
	quoted := dialect.Quote(column)
	switch dialect {
	case db.SQLite:
		return "strftime('" + formats.sqlite + "', " + quoted + ")", nil
	case db.MySQL, db.MariaDB:
		return "date_format(" + quoted + ", '" + formats.mysql + "')", nil
	case db.Postgres:
		return "to_char(to_timestamp(floor(extract(epoch from " + quoted + "))) at time zone 'UTC', '" + formats.postgres + "')", nil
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

// count returns the number of periods from the one start falls in to the
// one end falls in, without building them, or 0 when end is before start.
func (i Interval) count(start, end time.Time) int64 {
	if start.After(end) {
		return 0
	}
	from, to := i.truncate(start), i.truncate(end)
	switch i {
	case Month:
		return int64(to.Year()-from.Year())*12 + int64(to.Month()-from.Month()) + 1
	case Year:
		return int64(to.Year()-from.Year()) + 1
	}

	// Periods shorter than a month have a fixed length in UTC.
	return (to.Unix()-from.Unix())/i.seconds() + 1
}

// seconds returns the length of a period shorter than a month.
func (i Interval) seconds() int64 {
	switch i {
	case Minute:
		return 60
	case Hour:
		return 60 * 60
	case Week:
		return 7 * 24 * 60 * 60
	}

	return 24 * 60 * 60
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
