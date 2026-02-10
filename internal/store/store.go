package store

import "context"

// Store is a minimal persistence interface so we can swap implementations
// (sqlite today, postgres tomorrow) without changing callers.
type Store interface {
	Health(ctx context.Context) error
	Close() error
}
