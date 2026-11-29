package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// Gestión de operadores desde la consola (solo administradores) y de la propia cuenta.

// OperatorSummary es la fila de la lista de usuarios (sin secretos).
type OperatorSummary struct {
	ID           int64      `json:"id"`
	Username     string     `json:"username"`
	DisplayName  string     `json:"display_name"`
	Role         string     `json:"role"`
	Disabled     bool       `json:"disabled"`
	HasTOTP      bool       `json:"has_totp"`
	Passkeys     int        `json:"passkeys"`
	TempPassword bool       `json:"temp_password"`
	TempUntil    *time.Time `json:"temp_until,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	LastLoginAt  *time.Time `json:"last_login_at,omitempty"`
}

// ListOperators devuelve todos los operadores, por nombre de usuario.
func (s *Store) ListOperators(ctx context.Context) ([]OperatorSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT o.id, o.username, coalesce(o.display_name, ''), o.role, o.disabled_at IS NOT NULL,
		       coalesce(length(o.totp_secret_enc), 0) > 0,
		       (SELECT count(*) FROM operator_passkeys p WHERE p.operator_id = o.id),
		       o.password_temp_until, o.created_at,
		       (SELECT max(created_at) FROM operator_sessions s WHERE s.operator_id = o.id)
		FROM operators o ORDER BY o.username`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []OperatorSummary
	for rows.Next() {
		var o OperatorSummary
		if err := rows.Scan(&o.ID, &o.Username, &o.DisplayName, &o.Role, &o.Disabled, &o.HasTOTP, &o.Passkeys,
			&o.TempUntil, &o.CreatedAt, &o.LastLoginAt); err != nil {
			return nil, err
		}
		o.TempPassword = o.TempUntil != nil
		out = append(out, o)
	}
	return out, rows.Err()
}

// OperatorByID busca un operador por id.
func (s *Store) OperatorByID(ctx context.Context, id int64) (*Operator, error) {
	return scanOperator(s.pool.QueryRow(ctx, `SELECT `+operatorCols+` FROM operators o WHERE o.id=$1`, id))
}

// CreateOperatorTemp crea un operador sin segundo factor y con contraseña temporal.
func (s *Store) CreateOperatorTemp(ctx context.Context, username, displayName, passwordHash, role string, tempUntil time.Time) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO operators (username, display_name, password_hash, role, password_temp_until)
		 VALUES ($1, nullif($2, ''), $3, $4, $5) RETURNING id`,
		username, displayName, passwordHash, role, tempUntil).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrDuplicateLogin
	}
	return id, err
}

// UpdateOperator cambia el nombre visible y el rol.
func (s *Store) UpdateOperator(ctx context.Context, id int64, displayName, role string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE operators SET display_name=nullif($2, ''), role=$3 WHERE id=$1`, id, displayName, role)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// revokeAll cierra las sesiones de consola del operador, salvo keep (si no es nil).
func revokeAll(ctx context.Context, tx pgx.Tx, id int64, keep []byte, now time.Time) error {
	_, err := tx.Exec(ctx, `UPDATE operator_sessions SET revoked_at=$2
		WHERE operator_id=$1 AND revoked_at IS NULL AND ($3::bytea IS NULL OR token_hash <> $3)`, id, now, keep)
	return err
}

func (s *Store) inTx(ctx context.Context, fn func(pgx.Tx) error) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// updateAndRevoke ejecuta un UPDATE de un operador y luego cierra sus sesiones.
func (s *Store) updateAndRevoke(ctx context.Context, id int64, keep []byte, now time.Time, revoke bool, sql string, args ...any) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, sql, append([]any{id}, args...)...)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if !revoke {
			return nil
		}
		return revokeAll(ctx, tx, id, keep, now)
	})
}

// ResetOperatorAccess pone una contraseña temporal nueva, borra el segundo factor
// (TOTP y passkeys) y cierra todas las sesiones del operador.
func (s *Store) ResetOperatorAccess(ctx context.Context, id int64, passwordHash string, tempUntil, now time.Time) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE operators SET password_hash=$2, password_temp_until=$3,
			totp_secret_enc=NULL, totp_last_step=0 WHERE id=$1`, id, passwordHash, tempUntil)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `DELETE FROM operator_passkeys WHERE operator_id=$1`, id); err != nil {
			return err
		}
		return revokeAll(ctx, tx, id, nil, now)
	})
}

// SetOperatorDisabled desactiva (y cierra sus sesiones) o reactiva un operador.
func (s *Store) SetOperatorDisabled(ctx context.Context, id int64, disabled bool, now time.Time) error {
	var at *time.Time
	if disabled {
		at = &now
	}
	return s.updateAndRevoke(ctx, id, nil, now, disabled, `UPDATE operators SET disabled_at=$2 WHERE id=$1`, at)
}

// CompleteOperatorSetup guarda la contraseña propia y el TOTP de una cuenta nueva o
// restablecida y marca el paso TOTP ya usado (anti-replay).
func (s *Store) CompleteOperatorSetup(ctx context.Context, id int64, passwordHash string, totpEnc []byte, step int64) error {
	return s.updateAndRevoke(ctx, id, nil, time.Time{}, false,
		`UPDATE operators SET password_hash=$2, password_temp_until=NULL, totp_secret_enc=$3, totp_last_step=$4 WHERE id=$1`,
		passwordHash, totpEnc, step)
}

// SetOperatorPassword cambia la contraseña y cierra las demás sesiones (keep es el
// hash del token de la sesión desde la que se hizo el cambio).
func (s *Store) SetOperatorPassword(ctx context.Context, id int64, passwordHash string, keep []byte, now time.Time) error {
	return s.updateAndRevoke(ctx, id, keep, now, true, `UPDATE operators SET password_hash=$2 WHERE id=$1`, passwordHash)
}

// ReplaceOperatorTOTP reemplaza el secreto TOTP de un operador y marca el paso usado.
func (s *Store) ReplaceOperatorTOTP(ctx context.Context, id int64, totpEnc []byte, step int64) error {
	return s.updateAndRevoke(ctx, id, nil, time.Time{}, false,
		`UPDATE operators SET totp_secret_enc=$2, totp_last_step=$3 WHERE id=$1`, totpEnc, step)
}
