# Trends for Laravel Go

A port of [flowframe/laravel-trend](https://github.com/Flowframe/laravel-trend) to [Laravel Go](https://laravel.com/go): count, sum, average, min and max a query's rows per minute, hour, day, week, month or year, with every period of the range present, for charts and reports.

- Any query: a model, a constrained model query or a `db.Table` query
- Six intervals, with dates formatted as the Laravel package formats them
- Periods without rows filled in with zero
- A limit on the number of periods, so a range from a request can't exhaust memory
- SQLite, PostgreSQL, MySQL and MariaDB, grouped in the database
- Column names checked before they reach SQL

> **Status:** early release (`v0.x`). The API may change before `v1.0.0`; breaking changes will be listed in the release notes.

## Installation

```shell
go get github.com/orhan17/laravel-trend-go
```

The package has no service provider or configuration, so there's nothing to register.

## Usage

Start a trend with `trend.Model` or `trend.Query`, set its range and interval, and read an aggregate:

```go
import trend "github.com/orhan17/laravel-trend-go"

func Signups(r *web.Request) *web.Response {
	now := date.Now(r)

	signups, err := trend.Model[models.User]().
		Between(now.AddDate(-1, 0, 0), now).
		PerMonth().
		Count(r)
	if err != nil {
		return web.Fail(err)
	}

	return web.JSON(signups)
}
```

```json
[
	{"date": "2025-12", "aggregate": 0},
	{"date": "2026-01", "aggregate": 42},
	{"date": "2026-02", "aggregate": 17}
]
```

Each `trend.Value` has the period's `Date` and its `Aggregate`. Every period from the one `start` falls in to the one `end` falls in is there, in order, and a period without rows has a zero aggregate. Both ends of the range are inclusive, so pass the last instant you want counted, such as `end.AddDate(0, 0, 1).Add(-time.Nanosecond)` for the end of a day. A range whose end is before its start has no periods, so its trend is an empty list.

### Constraining the query

`trend.Query` takes any `*db.Query`. To start from a model query, turn it into one with `Select()`:

```go
paid := model.Query[models.Order]().WhereEq("status", "paid").Select()

revenue, err := trend.Query(paid).
	Between(start, end).
	PerDay().
	Sum[numeric.Decimal](r, "total")
```

The trend replaces the query's select list and ordering with its own, and keeps its conditions and joins.

A query with a limit, an offset, a group by, a having clause, a union or a lock fails with `trend.ErrUnsupportedQuery` before it runs. Grouping such a query by period would change what it reads: a limit would cut the periods, and a group by would split each period into groups. To trend the rows such a query reads, wrap it in a subquery with `db.TableSub`, named after the table, so a column named with its table still matches:

```go
paidOrRefunded := db.Table("orders").WhereEq("status", "paid").
	UnionAll(db.Table("orders").WhereEq("status", "refunded"))

orders, err := trend.Query(db.TableSub(paidOrRefunded, "orders")).
	Between(start, end).
	PerDay().
	Count(r)
```

### Intervals

| Method | Dates |
| --- | --- |
| `PerMinute()` | `2026-12-03 14:05:00` |
| `PerHour()` | `2026-12-03 14:00` |
| `PerDay()` | `2026-12-03` |
| `PerWeek()` | `2026-49`, the ISO year and week. Weeks start on Monday |
| `PerMonth()` | `2026-12` |
| `PerYear()` | `2026` |

`Interval(trend.Week)` sets the interval from a value, such as one chosen in a dashboard.

### Aggregates

| Method | Reads |
| --- | --- |
| `Count(ctx)` | The number of rows |
| `CountDistinct(ctx, column)` | The number of distinct values of the column, such as the users who ordered |
| `Sum[V](ctx, column)` | The sum of the column |
| `Average[V](ctx, column)` | The average of the column |
| `Min[V](ctx, column)` | The smallest value of the column |
| `Max[V](ctx, column)` | The largest value of the column |
| `Aggregate[V](ctx, column, function)` | `count`, `sum`, `avg`, `min` or `max` of the column |

`V` is the type each aggregate scans into, such as `int64`, `float64` or `numeric.Decimal`. Read averages as `float64` or `numeric.Decimal`, since the average of integers may have a fraction. A period whose values are all `NULL` has the zero `V`; to tell it apart from a real zero, scan into a pointer, such as `Max[*int64]`, which is `nil` for those periods. To count the rows where a column isn't `NULL`, use `Aggregate[int64](ctx, "email", "count")`.

Aggregates take a column, not an expression. To aggregate an expression, select it as a column of a subquery:

```go
lines := db.TableSub(db.Table("order_lines").SelectRaw("*, price * quantity as amount"), "order_lines")

revenue, err := trend.Query(lines).Between(start, end).PerDay().Sum[numeric.Decimal](r, "amount")
```

### The date column

Trends group by `created_at`. To group by another column, name it with `DateColumn`, with its table when the query joins another one:

```go
trend.Model[models.Order]().DateColumn("paid_at")
```

The date column may be a timestamp or a date column, such as one that holds a `date.Date`. A date counts as its midnight, so a range that starts at noon leaves out the dates of its first day on every database.

Column names must be plain names, such as `paid_at` or `orders.paid_at`, and the aggregate function one of the five above. Anything else, such as a name with quotes or spaces, fails with `trend.ErrInvalidColumn` or `trend.ErrInvalidAggregate` before the query runs, so a column a user picks can't inject SQL. Still check such a column against a list of the ones they may chart, because a valid name may be a column they shouldn't read.

### Time zones

Laravel Go's drivers store times in UTC, so trends use UTC periods: a day is a UTC day. `Between` converts its times to UTC, so a range from midnight in Baku starts at 20:00 UTC on the day before, and its first period is that UTC day.

On PostgreSQL, a `timestamptz` column, such as one from a PHP application's `timestampsTz()`, is grouped by its UTC time too, even when the URL sets the session's `timezone`. On MySQL and MariaDB, a `TIMESTAMP` column reads in the session's time zone, which Laravel Go sets to UTC; if the URL sets another `time_zone`, trends over such a column group its rows by that time zone, so leave it unset. `DATETIME` columns, which Laravel Go's `Timestamp` creates, don't depend on the session.

When the database returns a date that isn't one of the range's periods, which means it grouped the rows in another time zone, the trend fails with `trend.ErrUnexpectedDate` instead of leaving the rows out.

### Reusing a trend

Like `db.Query`, every method returns a new trend and leaves the one it's called on unchanged, so you may build several trends from one:

```go
lastYear := trend.Model[models.Order]().Between(start, end)

daily, err := lastYear.PerDay().Count(ctx)
monthly, err := lastYear.PerMonth().Sum[int64](ctx, "total")
```

### Limits

A range from a request decides how many periods a trend builds, and a year per minute is over half a million. So a trend builds at most `trend.DefaultMaxPeriods` periods, 10,000, which is a year per hour or about a week per minute. A longer range fails with `trend.ErrTooManyPeriods` before the query runs. `MaxPeriods` sets another limit:

```go
minutes, err := trend.Model[models.Order]().
	Between(start, end).
	PerMinute().
	MaxPeriods(50_000).
	Count(ctx)
```

A range that starts or ends at the zero `time.Time`, such as a date parameter that was empty, fails with `trend.ErrZeroTime`. Still validate the range and the interval of a request, so a user gets a clear message rather than an error.

### Errors

A trend without `Between` fails with `trend.ErrNoRange`, and one without an interval with `trend.ErrNoInterval`. An unknown interval fails with `trend.ErrInvalidInterval`. A range at the zero time fails with `trend.ErrZeroTime`, a range with too many periods with `trend.ErrTooManyPeriods`, and a query with a limit, a group by or a union with `trend.ErrUnsupportedQuery`. These errors come before the query runs. A date the database returns outside the range's periods fails with `trend.ErrUnexpectedDate`.

## Testing

The package's tests run on SQLite with `go test -race ./...`. To run them on PostgreSQL, MySQL and MariaDB too, set the URLs of servers whose user may create databases. The tests of a database whose URL isn't set are skipped:

```shell
TRENDS_TEST_POSTGRES_URL='postgres://postgres:secret@127.0.0.1:5432/trends?sslmode=disable' \
TRENDS_TEST_MYSQL_URL='mysql://root:secret@127.0.0.1:3306/trends' \
TRENDS_TEST_MARIADB_URL='mariadb://root:secret@127.0.0.1:3307/trends' \
go test -race ./...
```

The CI runs them on PostgreSQL, MySQL and MariaDB.

## Differences from the Laravel package

- **Typed aggregates:** `Sum`, `Average`, `Min`, `Max` and `Aggregate` take the type to scan into, where the Laravel package returns whatever the driver reads. Empty periods have the zero value of that type.
- **`count` with a column:** `Count` takes no column and counts rows, as `count()` does. Count a column with `Aggregate[int64](ctx, column, "count")`.
- **No expressions:** the Laravel package puts the aggregated column in the SQL as it is, so `count('distinct user_id')` or `sum('price * quantity')` work there. Here a column is a column: count distinct values with `CountDistinct`, and select an expression as a column of a subquery, as [Aggregates](#aggregates) shows.
- **Checked names:** the date column, the aggregated column and the aggregate function are checked and quoted. The Laravel package puts them in the SQL as they are.
- **No `dateAlias`:** the alias of the date in the SQL is internal, and the date is always `Date` in the results, so there's nothing to rename.
- **Periods start at the start of a period:** the Laravel package steps from the exact start time, so a monthly trend from January 31 skips February, and a trend per minute from 10:00:30 to 10:03:10 has no 10:03. Here the first period is the one the start falls in, and the last the one the end falls in.
- **ISO weeks on every database:** weeks are ISO weeks labeled with the ISO year, such as `2025-01` for the week of Monday 2024-12-30. The Laravel package labels empty weeks with the calendar year, and SQLite and MySQL number weeks their own way, so its weekly trends could repeat or skip weeks near New Year.
- **The same dates on every database:** the Laravel package's PostgreSQL hours read `14:00:00` where its empty hours read `14:00`, which split one hour in two. Every database here gives `2026-12-03 14:00`.
- **UTC periods:** periods are UTC periods, and `Between` converts its times to UTC. There's no per time zone grouping, because SQLite has no time zone database and MySQL's `CONVERT_TZ` needs time zone tables that most servers don't load, so the same trend would differ from one database to another.
- **Only the range's periods:** the results hold exactly the range's periods. The Laravel package appends any date the database returns that no empty period matched, where a trend here fails with `trend.ErrUnexpectedDate`.
- **Queries the trend can't group:** the Laravel package groups a query with a limit or a group by as it is, which silently cuts periods or splits them into groups. A trend here fails with `trend.ErrUnsupportedQuery`.
- **A limit on the periods:** a trend builds at most 10,000 periods unless `MaxPeriods` allows more. The Laravel package builds as many as the range has.
- **Immutable trends:** every method returns a new trend, where the Laravel package changes the one it's called on.
- **Connections:** a trend runs on the connection of its `db.Query`, from `On` or the context. A model query's `On` doesn't carry over to the `*db.Query` that `Select()` returns, so bind the context to the connection with `conn.Context(ctx)` instead.

## Contributing

Contributions are welcome, from bug reports to the features of the Laravel package that aren't ported yet. If you use the package and miss something, open an issue or send a pull request. [CONTRIBUTING.md](CONTRIBUTING.md) explains how to run the checks.

## License

MIT. See [LICENSE.md](LICENSE.md).
