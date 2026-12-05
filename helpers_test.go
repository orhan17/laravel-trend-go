package trend_test

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/date"
	"go.laravel.com/db"
	"go.laravel.com/db/mysql"
	"go.laravel.com/db/postgres"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"

	trend "github.com/orhan17/laravel-trend-go"
)

// Order is the model the tests build trends over.
type Order struct {
	ID        int64      `json:"id"`
	Status    string     `json:"status"`
	Total     int64      `json:"total"`
	Weight    *float64   `json:"weight"`
	Limit     int64      `json:"limit"`
	PaidAt    *time.Time `json:"paid_at"`
	DueOn     *date.Date `json:"due_on"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

func createOrdersTable(ctx context.Context) error {
	return schema.Create(ctx, "orders", func(table *schema.Blueprint) {
		table.ID()
		table.String("status").Default("paid")
		table.BigInteger("total").Default(0)
		table.Double("weight").Nullable()
		// limit is a reserved word, which only a quoted column name may be.
		table.BigInteger("limit").Default(0)
		table.Timestamp("paid_at").Nullable()
		table.Date("due_on").Nullable()
		table.Timestamps()
	})
}

// databases returns the DATABASE_URL of each database the tests run on:
// SQLite always, and PostgreSQL, MySQL and MariaDB when their URLs are set:
//
//	TRENDS_TEST_POSTGRES_URL=postgres://postgres:secret@127.0.0.1:5432/trends?sslmode=disable
//	TRENDS_TEST_MYSQL_URL=mysql://root:secret@127.0.0.1:3306/trends
//	TRENDS_TEST_MARIADB_URL=mariadb://root:secret@127.0.0.1:3307/trends
func databases(t *testing.T) map[string]string {
	urls := map[string]string{"sqlite": "sqlite:" + filepath.Join(t.TempDir(), "database.sqlite")}
	if u := os.Getenv("TRENDS_TEST_POSTGRES_URL"); u != "" {
		urls["postgres"] = u
	}
	if u := os.Getenv("TRENDS_TEST_MYSQL_URL"); u != "" {
		urls["mysql"] = u
	}
	if u := os.Getenv("TRENDS_TEST_MARIADB_URL"); u != "" {
		urls["mariadb"] = u
	}

	return urls
}

// eachDatabase runs test on a fresh application for every database.
func eachDatabase(t *testing.T, test func(t *testing.T, ctx context.Context)) {
	t.Helper()

	urls := databases(t)
	for _, name := range slices.Sorted(maps.Keys(urls)) {
		url := urls[name]
		t.Run(name, func(t *testing.T) {
			test(t, newContext(t, url))
		})
	}
}

// newContext returns the context of a new application on the database at
// url, with the orders table.
func newContext(t *testing.T, url string) context.Context {
	t.Helper()

	client := laraveltest.New(t, laravel.Options{
		Drivers:    []db.Driver{sqlite.Driver, postgres.Driver, mysql.Driver},
		Migrations: []db.Migration{{Name: "0001_01_01_000000_create_orders_table", Run: createOrdersTable}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": url}), laraveltest.RefreshDatabase)

	return client.Context()
}

// at parses a UTC time such as "2026-03-01 14:05:09".
func at(t testing.TB, value string) time.Time {
	t.Helper()

	tm, err := time.ParseInLocation(time.DateTime, value, time.UTC)
	if err != nil {
		t.Fatal(err)
	}

	return tm
}

// orders creates an order created at each time, with a total of 1.
func orders(t testing.TB, ctx context.Context, times ...string) {
	t.Helper()

	for _, value := range times {
		create(t, ctx, Order{Total: 1, CreatedAt: at(t, value)})
	}
}

func create(t testing.TB, ctx context.Context, order Order) {
	t.Helper()

	if order.Status == "" {
		order.Status = "paid"
	}
	if err := model.Create(ctx, &order); err != nil {
		t.Fatal(err)
	}
}

// v builds the expected values: dates, each followed by its aggregate.
func v[V any](pairs ...any) []trend.Value[V] {
	values := []trend.Value[V]{}
	for i := 0; i < len(pairs); i += 2 {
		values = append(values, trend.Value[V]{Date: pairs[i].(string), Aggregate: pairs[i+1].(V)})
	}

	return values
}

func assertValues[V comparable](t testing.TB, got []trend.Value[V], err error, want []trend.Value[V]) {
	t.Helper()

	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}
}
