package executor

import (
	"context"
	"time"
)

// SetRenew replaces how p renews leases, to simulate an instance that has lost
// the database while its runs are still going.
func SetRenew(p *Pool, renew func(ctx context.Context, id string, until time.Time) (bool, error)) {
	p.renew = renew
}
