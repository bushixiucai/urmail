package db

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SQLC represents timestamptz as Unix microseconds, with zero for SQL NULL.
// Keep native time.Time and pgtype.Timestamptz behavior for all other callers.
type microsecondTimestampCodec struct{ *pgtype.TimestamptzCodec }

type microsecondScan struct{ pgtype.ScanPlan }

func (p microsecondScan) Scan(src []byte, target any) error {
	var value pgtype.Timestamptz
	if err := p.ScanPlan.Scan(src, &value); err != nil {
		return err
	}
	if value.InfinityModifier != pgtype.Finite {
		return fmt.Errorf("infinite timestamp cannot be represented in Unix microseconds")
	}
	result := target.(*int64)
	*result = 0
	if value.Valid {
		*result = value.Time.UnixMicro()
	}
	return nil
}

func (c microsecondTimestampCodec) PlanScan(m *pgtype.Map, oid uint32, format int16, target any) pgtype.ScanPlan {
	if _, ok := target.(*int64); ok {
		plan := c.TimestamptzCodec.PlanScan(m, oid, format, &pgtype.Timestamptz{})
		if plan != nil {
			return microsecondScan{plan}
		}
	}
	return c.TimestamptzCodec.PlanScan(m, oid, format, target)
}

type microsecondEncode struct{ pgtype.EncodePlan }

func (p microsecondEncode) Encode(value any, buf []byte) ([]byte, error) {
	micro := value.(int64)
	if micro == 0 {
		return nil, nil
	}
	return p.EncodePlan.Encode(pgtype.Timestamptz{Time: time.UnixMicro(micro), Valid: true}, buf)
}

func (c microsecondTimestampCodec) PlanEncode(m *pgtype.Map, oid uint32, format int16, value any) pgtype.EncodePlan {
	if _, ok := value.(int64); ok {
		plan := c.TimestamptzCodec.PlanEncode(m, oid, format, pgtype.Timestamptz{})
		if plan != nil {
			return microsecondEncode{plan}
		}
	}
	return c.TimestamptzCodec.PlanEncode(m, oid, format, value)
}

func openConfiguredPool(ctx context.Context, config *pgxpool.Config) (*pgxpool.Pool, error) {
	previous := config.AfterConnect
	config.AfterConnect = func(ctx context.Context, conn *pgx.Conn) error {
		conn.TypeMap().RegisterType(&pgtype.Type{Name: "timestamptz", OID: pgtype.TimestamptzOID, Codec: microsecondTimestampCodec{&pgtype.TimestamptzCodec{}}})
		if previous != nil {
			return previous(ctx, conn)
		}
		return nil
	}
	return pgxpool.NewWithConfig(ctx, config)
}

// OpenPGXPool opens a raw pool for services using role-specific connection URLs.
func OpenPGXPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	return openConfiguredPool(ctx, config)
}
