package store

import "context"

// TryLock takes a session-level Postgres advisory lock named key without blocking.
// ok=false means another session holds it. Call unlock when done (also safe if ok=false).
// The lock is tied to a connection from a dedicated lock pool (never the work pool) and is released if the process dies.
func (s *Store) TryLock(ctx context.Context, key string) (unlock func(), ok bool, err error) {
	conn, err := s.locks.Acquire(ctx)
	if err != nil {
		return func() {}, false, err
	}
	var got bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 0))`, key).Scan(&got); err != nil {
		conn.Release()
		return func() {}, false, err
	}
	if !got {
		conn.Release()
		return func() {}, false, nil
	}
	return func() {
		// Use a fresh context: ctx may already be cancelled during shutdown.
		_, _ = conn.Exec(context.Background(), `SELECT pg_advisory_unlock(hashtextextended($1, 0))`, key)
		conn.Release()
	}, true, nil
}
