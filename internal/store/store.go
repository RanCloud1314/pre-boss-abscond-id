package store

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "github.com/jackc/pgx/v5/stdlib"
	"golang.org/x/crypto/bcrypt"
	_ "modernc.org/sqlite"
)

//go:embed schema_*.sql
var schemaFS embed.FS

type Store struct {
	DB     *sql.DB
	Driver string
}

func Open(ctx context.Context, driver, dsn string) (*Store, error) {
	driver = strings.ToLower(strings.TrimSpace(driver))
	if driver == "" {
		driver = "sqlite"
	}
	if driver == "postgres" || driver == "postgresql" {
		driver = "pgx"
	} else if driver != "sqlite" {
		return nil, fmt.Errorf("不支持的数据库驱动: %s", driver)
	}
	if driver == "sqlite" {
		if dsn == "" {
			dsn = "data/miniidc.db"
		}
		if dir := filepath.Dir(dsn); dir != "." && dir != "" && !strings.HasPrefix(dsn, "file:") {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return nil, err
			}
		}
	}
	db, err := sql.Open(driver, dsn)
	if err != nil {
		return nil, err
	}
	if driver == "sqlite" {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(8)
	}
	if err = db.PingContext(ctx); err != nil {
		db.Close()
		return nil, err
	}
	return &Store{DB: db, Driver: driver}, nil
}

func (s *Store) Migrate(ctx context.Context) error {
	name := "schema_sqlite.sql"
	if s.Driver == "pgx" {
		name = "schema_postgres.sql"
	}
	b, err := schemaFS.ReadFile(name)
	if err != nil {
		return err
	}
	if _, err = s.DB.ExecContext(ctx, string(b)); err != nil {
		return err
	}
	if s.Driver == "sqlite" {
		for _, q := range []string{
			"ALTER TABLE hosts ADD COLUMN cost_amount REAL NOT NULL DEFAULT 0",
			"ALTER TABLE hosts ADD COLUMN display_amount REAL",
			"ALTER TABLE hosts ADD COLUMN billing_cycle_label TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN renew_qr_path TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN support_qr_path TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN support_qr_enabled BOOLEAN NOT NULL DEFAULT false",
			"ALTER TABLE upstream_config ADD COLUMN site_name TEXT NOT NULL DEFAULT 'MiniIDC'",
			"ALTER TABLE upstream_config ADD COLUMN icon_path TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN default_template TEXT NOT NULL DEFAULT 'default'",
			"ALTER TABLE upstream_config ADD COLUMN verify_enabled BOOLEAN NOT NULL DEFAULT false",
			"ALTER TABLE upstream_config ADD COLUMN verify_grace_hours INTEGER NOT NULL DEFAULT 24",
			"ALTER TABLE upstream_config ADD COLUMN verify_app_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN verify_app_key TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE upstream_config ADD COLUMN announcement TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE hosts ADD COLUMN verify_required BOOLEAN NOT NULL DEFAULT false",
			"ALTER TABLE users ADD COLUMN verify_status INTEGER NOT NULL DEFAULT 0",
			"ALTER TABLE users ADD COLUMN verify_name TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE users ADD COLUMN verify_idcard TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE users ADD COLUMN certify_id TEXT NOT NULL DEFAULT ''",
			"ALTER TABLE users ADD COLUMN certify_deadline TIMESTAMP",
			"ALTER TABLE users ADD COLUMN verify_updated_at TIMESTAMP",
		} {
			if _, err = s.DB.ExecContext(ctx, q); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column") {
				return err
			}
		}
	}
	return nil
}

func (s *Store) BootstrapAdmin(ctx context.Context, username, password string) error {
	var exists bool
	if err := s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE role='admin')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	return s.insertAdmin(ctx, username, password)
}

func (s *Store) SetAdminPassword(ctx context.Context, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}
	res, err := s.DB.ExecContext(ctx, "UPDATE users SET password_hash=$1,status='active' WHERE username='admin' AND role='admin'", hash)
	if err != nil {
		return err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		return nil
	}
	var exists bool
	if err = s.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM users WHERE username='admin' OR email='admin')").Scan(&exists); err != nil {
		return err
	}
	if exists {
		return errors.New("admin 用户名或邮箱已被非管理员占用")
	}
	return s.insertAdmin(ctx, "admin", password)
}

func (s *Store) insertAdmin(ctx context.Context, username, password string) error {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash admin password: %w", err)
	}
	_, err = s.DB.ExecContext(ctx, "INSERT INTO users(username,email,password_hash,role,status) VALUES($1,$2,$3,'admin','active')", username, username, hash)
	return err
}

func (s *Store) EnsureUpstreamConfig(ctx context.Context, baseURL, account, secret string) error {
	_, err := s.DB.ExecContext(ctx, "INSERT INTO upstream_config(id,base_url,account,secret_key) VALUES(1,$1,$2,$3) ON CONFLICT (id) DO NOTHING", baseURL, account, secret)
	return err
}
