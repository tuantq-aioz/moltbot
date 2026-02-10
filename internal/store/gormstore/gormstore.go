package gormstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"

	"moltbot/internal/store"
)

type Options struct {
	Driver string
	DSN    string
}

type Store struct {
	db    *gorm.DB
	sqlDB *sql.DB
}

var _ store.Store = (*Store)(nil)

func Open(ctx context.Context, o Options) (*Store, error) {
	driver := strings.ToLower(strings.TrimSpace(o.Driver))
	if driver == "" {
		driver = "sqlite"
	}
	dsn := strings.TrimSpace(o.DSN)
	if dsn == "" {
		return nil, errors.New("database.dsn is required")
	}

	// Keep logging quiet by default; callers can wrap with their own logger later.
	gcfg := &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	}

	var dial gorm.Dialector
	switch driver {
	case "sqlite", "sqlite3":
		ensureSQLiteDir(dsn)
		dial = sqlite.Open(dsn)
	case "postgres", "postgresql":
		dial = postgres.Open(dsn)
	default:
		return nil, fmt.Errorf("unsupported database.driver %q (expected sqlite or postgres)", driver)
	}

	db, err := gorm.Open(dial, gcfg)
	if err != nil {
		return nil, err
	}

	sqlDB, err := db.DB()
	if err != nil {
		return nil, err
	}

	// Basic pool defaults (fine for local sqlite; works for postgres too).
	sqlDB.SetConnMaxLifetime(30 * time.Minute)
	sqlDB.SetMaxOpenConns(10)
	sqlDB.SetMaxIdleConns(10)

	s := &Store{db: db, sqlDB: sqlDB}
	if err := s.Health(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Store) Health(ctx context.Context) error {
	if s == nil || s.sqlDB == nil {
		return errors.New("store not initialized")
	}
	return s.sqlDB.PingContext(ctx)
}

func (s *Store) Close() error {
	if s == nil || s.sqlDB == nil {
		return nil
	}
	return s.sqlDB.Close()
}

func ensureSQLiteDir(dsn string) {
	// For our default DSN we use a plain file path; create its parent directory.
	// If DSN looks like URI ("file:...") we skip (user-managed).
	if strings.HasPrefix(dsn, "file:") || strings.Contains(dsn, "mode=") {
		return
	}
	dir := filepath.Dir(dsn)
	if dir == "." || dir == "" {
		return
	}
	_ = os.MkdirAll(dir, 0o755)
}
