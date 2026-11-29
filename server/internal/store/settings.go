package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Setting devuelve el JSON de un ajuste (ErrNotFound si nunca se guardó).
func (s *Store) Setting(ctx context.Context, key string) ([]byte, error) {
	var v []byte
	err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key=$1`, key).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return v, err
}

// SaveSetting guarda un ajuste.
func (s *Store) SaveSetting(ctx context.Context, key string, value []byte, operatorID *int64, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO settings (key, value, updated_at, updated_by) VALUES ($1,$2,$3,$4)
		ON CONFLICT (key) DO UPDATE SET value=$2, updated_at=$3, updated_by=$4`, key, value, now, operatorID)
	return err
}

// TouchOperatorSession anota actividad en una sesión de consola que sigue vigente
// (una sesión ya cerrada por inactividad, activeSince, no se revive).
func (s *Store) TouchOperatorSession(ctx context.Context, tokenHash []byte, now, activeSince time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE operator_sessions SET last_activity_at=$2
		WHERE token_hash=$1 AND revoked_at IS NULL AND last_activity_at < $2 AND last_activity_at > $3`,
		tokenHash, now, activeSince)
	return err
}

// SessionLastActivity devuelve la última actividad de una sesión vigente.
func (s *Store) SessionLastActivity(ctx context.Context, tokenHash []byte) (time.Time, error) {
	var t time.Time
	err := s.pool.QueryRow(ctx, `SELECT last_activity_at FROM operator_sessions
		WHERE token_hash=$1 AND revoked_at IS NULL`, tokenHash).Scan(&t)
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	return t, err
}
