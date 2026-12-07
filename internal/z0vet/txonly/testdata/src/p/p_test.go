package p

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// a test lays its own tables on the pool: not reported
func TestSetup(t *testing.T) {
	_, _ = (&pgxpool.Pool{}).Exec(context.Background(), "CREATE TABLE t (id int)")
}
