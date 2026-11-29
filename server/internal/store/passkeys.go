package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Passkeys (WebAuthn) de los operadores.

var (
	ErrDuplicatePasskey = errors.New("esa passkey ya está registrada")
	// ErrLastFactor: no se puede quitar el único segundo factor de una cuenta.
	ErrLastFactor = errors.New("es tu único segundo factor: registra otro antes de quitarlo")
)

// Passkey es una passkey registrada. Credential es el webauthn.Credential en JSON.
type Passkey struct {
	ID           int64      `json:"id"`
	CredentialID []byte     `json:"-"`
	Name         string     `json:"name"`
	Credential   []byte     `json:"-"`
	CreatedAt    time.Time  `json:"created_at"`
	LastUsedAt   *time.Time `json:"last_used_at,omitempty"`
}

// ListPasskeys devuelve las passkeys del operador, de la más vieja a la más nueva.
func (s *Store) ListPasskeys(ctx context.Context, operatorID int64) ([]Passkey, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, credential_id, name, credential, created_at, last_used_at
		FROM operator_passkeys WHERE operator_id=$1 ORDER BY id`, operatorID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Passkey{}
	for rows.Next() {
		var p Passkey
		if err := rows.Scan(&p.ID, &p.CredentialID, &p.Name, &p.Credential, &p.CreatedAt, &p.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// AddPasskey registra una passkey nueva.
func (s *Store) AddPasskey(ctx context.Context, operatorID int64, credentialID []byte, name string, credential []byte, now time.Time) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO operator_passkeys (operator_id, credential_id, name, credential, created_at)
		VALUES ($1,$2,$3,$4,$5) RETURNING id`, operatorID, credentialID, name, credential, now).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrDuplicatePasskey
	}
	return id, err
}

// TouchPasskey guarda el credential actualizado (contador de firmas, banderas) tras un uso.
func (s *Store) TouchPasskey(ctx context.Context, operatorID int64, credentialID, credential []byte, now time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE operator_passkeys SET credential=$3, last_used_at=$4
		WHERE operator_id=$1 AND credential_id=$2`, operatorID, credentialID, credential, now)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// lockFactors bloquea la fila del operador y cuenta sus segundos factores.
func lockFactors(ctx context.Context, tx pgx.Tx, operatorID int64) (hasTOTP bool, passkeys int, err error) {
	err = tx.QueryRow(ctx, `SELECT coalesce(length(totp_secret_enc), 0) > 0,
		(SELECT count(*) FROM operator_passkeys WHERE operator_id=$1)
		FROM operators WHERE id=$1 FOR UPDATE`, operatorID).Scan(&hasTOTP, &passkeys)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// DeletePasskey borra una passkey del operador, salvo que sea su único segundo factor.
func (s *Store) DeletePasskey(ctx context.Context, operatorID, id int64) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		hasTOTP, n, err := lockFactors(ctx, tx, operatorID)
		if err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM operator_passkeys WHERE id=$2 AND operator_id=$1)`,
			operatorID, id).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrNotFound
		}
		if !hasTOTP && n <= 1 {
			return ErrLastFactor
		}
		_, err = tx.Exec(ctx, `DELETE FROM operator_passkeys WHERE id=$2 AND operator_id=$1`, operatorID, id)
		return err
	})
}

// RemoveOperatorTOTP quita el TOTP del operador, salvo que no tenga passkeys.
func (s *Store) RemoveOperatorTOTP(ctx context.Context, operatorID int64) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		hasTOTP, n, err := lockFactors(ctx, tx, operatorID)
		if err != nil {
			return err
		}
		if !hasTOTP {
			return ErrNotFound
		}
		if n == 0 {
			return ErrLastFactor
		}
		_, err = tx.Exec(ctx, `UPDATE operators SET totp_secret_enc=NULL, totp_last_step=0 WHERE id=$1`, operatorID)
		return err
	})
}
