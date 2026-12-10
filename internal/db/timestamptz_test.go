package db_test

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/bushixiucai/urmail/internal/db"
	"github.com/bushixiucai/urmail/internal/testdb"
)

func TestPGSQLCTimestamptzRoundTrip(t *testing.T) {
	dsn := testdb.New(t)
	ctx := t.Context()
	pool, err := db.OpenPGXPool(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	want := time.Date(2026, 12, 10, 4, 13, 17, 123456000, time.UTC)
	earlier := time.Date(1950, 1, 2, 3, 4, 5, 789000000, time.UTC)
	for _, format := range []int16{pgx.BinaryFormatCode, pgx.TextFormatCode} {
		var native time.Time
		var micros, zero, old int64
		var timestamp, inf pgtype.Timestamptz
		err = pool.QueryRow(ctx, `SELECT $1::timestamptz,$2::timestamptz,$3::timestamptz,$4::timestamptz,$5::timestamptz,'infinity'::timestamptz`,
			pgx.QueryResultFormats{format}, want.UnixMicro(), want, int64(0), earlier.UnixMicro(), pgtype.Timestamptz{Time: want, Valid: true}).Scan(&native, &micros, &zero, &old, &timestamp, &inf)
		if err != nil {
			t.Fatal(err)
		}
		if !native.Equal(want) || micros != want.UnixMicro() || zero != 0 || old != earlier.UnixMicro() || !timestamp.Valid || !timestamp.Time.Equal(want) || inf.InfinityModifier != pgtype.Infinity {
			t.Fatalf("format %d: native=%v micros=%d zero=%d old=%d timestamp=%v inf=%v", format, native, micros, zero, old, timestamp, inf)
		}
	}
}
