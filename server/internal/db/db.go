// Package db abre el pool de Postgres y aplica las migraciones embebidas.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

//go:embed migrations/*.sql
var migrations embed.FS

// WithPassword inserta password en la URL si la URL no trae una.
func WithPassword(dsn, password string) (string, error) {
	if password == "" {
		return dsn, nil
	}
	u, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("DATABASE_URL inválida")
	}
	if u.User == nil {
		return "", fmt.Errorf("DATABASE_URL debe incluir el usuario")
	}
	if _, has := u.User.Password(); has {
		return dsn, nil
	}
	u.User = url.UserPassword(u.User.Username(), password)
	return u.String(), nil
}

// Open abre un pool y comprueba la conexión, reintentando mientras Postgres arranca.
func Open(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, fmt.Errorf("DATABASE_URL inválida")
	}
	cfg.MaxConns = 10
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		err = pool.Ping(ctx)
		if err == nil {
			return pool, nil
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			pool.Close()
			return nil, fmt.Errorf("no se pudo conectar a Postgres: %w", err)
		}
		time.Sleep(500 * time.Millisecond)
	}
}

// Migrate aplica las migraciones pendientes.
func Migrate(ctx context.Context, pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	return migrateSQL(ctx, sqlDB)
}

func migrateSQL(ctx context.Context, sqlDB *sql.DB) error {
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, mustSub())
	if err != nil {
		return err
	}
	_, err = p.Up(ctx)
	return err
}

// MigrateTo aplica las migraciones hasta la versión v (para restaurar un respaldo de
// una versión anterior: se arma su esquema, se cargan los datos y después Migrate).
func MigrateTo(ctx context.Context, pool *pgxpool.Pool, v int64) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, mustSub())
	if err != nil {
		return err
	}
	_, err = p.UpTo(ctx, v)
	return err
}

// LatestVersion es la última migración que trae este servidor (por los nombres de los
// archivos: 00017_algo.sql → 17).
func LatestVersion() (int64, error) {
	entries, err := fs.ReadDir(mustSub(), ".")
	if err != nil {
		return 0, err
	}
	var max int64
	for _, e := range entries {
		num, _, ok := strings.Cut(e.Name(), "_")
		if !ok || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		if v, err := strconv.ParseInt(num, 10, 64); err == nil && v > max {
			max = v
		}
	}
	if max == 0 {
		return 0, errors.New("sin migraciones")
	}
	return max, nil
}

// MigrateDownAll revierte todas las migraciones (solo para pruebas).
func MigrateDownAll(ctx context.Context, pool *pgxpool.Pool) error {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()
	p, err := goose.NewProvider(goose.DialectPostgres, sqlDB, mustSub())
	if err != nil {
		return err
	}
	_, err = p.DownTo(ctx, 0)
	return err
}
