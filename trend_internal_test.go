package trend

import (
	"errors"
	"testing"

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
		{db.Postgres, Week, `to_char("orders"."created_at", 'IYYY-IW')`},
		{db.Postgres, Year, `to_char("orders"."created_at", 'YYYY')`},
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
