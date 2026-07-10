package database

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/example/aws-auto-ip-recovery/backend/migrations"
	_ "github.com/go-sql-driver/mysql"
)

func Open(dsn string) (*sql.DB, error) {
	db, e := sql.Open("mysql", dsn)
	if e != nil {
		return nil, e
	}
	db.SetMaxOpenConns(30)
	db.SetMaxIdleConns(10)
	db.SetConnMaxLifetime(5 * time.Minute)
	return db, nil
}

func Wait(ctx context.Context, db *sql.DB) error {
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		if e := db.PingContext(ctx); e == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}

func Migrate(ctx context.Context, db *sql.DB) error {
	if _, e := db.ExecContext(ctx, "CREATE TABLE IF NOT EXISTS schema_migrations (version BIGINT PRIMARY KEY, applied_at DATETIME(6) NOT NULL) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4"); e != nil {
		return e
	}
	entries, e := migrations.FS.ReadDir(".")
	if e != nil {
		return e
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		v, e := strconv.ParseInt(strings.SplitN(entry.Name(), "_", 2)[0], 10, 64)
		if e != nil {
			return e
		}
		var exists int
		if e = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM schema_migrations WHERE version=?", v).Scan(&exists); e != nil {
			return e
		}
		if exists > 0 {
			continue
		}
		body, e := migrations.FS.ReadFile(entry.Name())
		if e != nil {
			return e
		}
		for _, statement := range splitSQL(string(body)) {
			if _, e = db.ExecContext(ctx, statement); e != nil {
				return fmt.Errorf("migration %s: %w", entry.Name(), e)
			}
		}
		if _, e = db.ExecContext(ctx, "INSERT INTO schema_migrations(version,applied_at) VALUES(?,UTC_TIMESTAMP(6))", v); e != nil {
			return e
		}
	}
	return nil
}

func splitSQL(s string) []string {
	var out []string
	for _, part := range strings.Split(s, ";") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
func Status(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, e := db.QueryContext(ctx, "SELECT version FROM schema_migrations ORDER BY version")
	if e != nil {
		return nil, e
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var v int64
		if e = rows.Scan(&v); e != nil {
			return nil, e
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
