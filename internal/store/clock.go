package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MaxClockSkew is the largest difference between an instance's clock and the
// database's that leases tolerate. Instances write leases with their own
// clock and recover other instances' expired leases with theirs; a worker that
// loses the database stops its run 5 s (a sixth of the default 30 s lease)
// before the lease expires by its own clock. Skew beyond that margin could let
// another instance start a retry while the attempt is still being stopped.
const MaxClockSkew = time.Second

// ClockSkew reports how far this process's clock is ahead of the database's
// (negative when behind). The database's clock is the common reference for
// every instance. It compares the database time with the local time half-way
// through the round trip, so network latency mostly cancels out.
func ClockSkew(ctx context.Context, pool *pgxpool.Pool) (time.Duration, error) {
	var dbNow time.Time
	before := time.Now()
	if err := pool.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&dbNow); err != nil {
		return 0, fmt.Errorf("read database clock: %w", err)
	}
	after := time.Now()
	local := before.Add(after.Sub(before) / 2)
	return local.Sub(dbNow), nil
}
