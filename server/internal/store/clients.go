package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrDuplicateClient indica que ya existe un cliente con esa empresa y ese nombre.
var ErrDuplicateClient = errors.New("ya existe un cliente con ese nombre en esa empresa")

// Client es un cliente del técnico.
type Client struct {
	ID            int64      `json:"id"`
	Company       *string    `json:"company,omitempty"`
	Name          string     `json:"name"`
	Notes         *string    `json:"notes,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	Sessions      int        `json:"sessions"`        // sesiones totales
	LiveSessions  int        `json:"live_sessions"`   // pendientes o conectadas ahora
	LastSessionAt *time.Time `json:"last_session_at"` // última sesión creada
}

const clientCols = `c.id, c.company, c.name, c.notes, c.created_at,
	(SELECT count(*) FROM support_sessions s WHERE s.client_id = c.id),
	(SELECT count(*) FROM support_sessions s WHERE s.client_id = c.id
		AND s.state IN ('pending','redeemed','agent_connected','consented','active')),
	(SELECT max(s.created_at) FROM support_sessions s WHERE s.client_id = c.id)`

func scanClient(row pgx.Row) (*Client, error) {
	var c Client
	err := row.Scan(&c.ID, &c.Company, &c.Name, &c.Notes, &c.CreatedAt, &c.Sessions, &c.LiveSessions, &c.LastSessionAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// CreateClient crea un cliente. company y notes pueden ir vacíos; la empresa se
// crea si no existe (y se usa como está escrita si ya existe con otras mayúsculas).
func (s *Store) CreateClient(ctx context.Context, company, name, notes string, operatorID int64, now time.Time) (*Client, error) {
	var id int64
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		company, err := ensureCompany(ctx, tx, company, &operatorID, now)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx, `INSERT INTO clients (company, name, notes, created_by, created_at)
			VALUES (nullif($1,''), $2, nullif($3,''), $4, $5) RETURNING id`, company, name, notes, operatorID, now).Scan(&id)
		if isUniqueViolation(err) {
			return ErrDuplicateClient
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	return s.Client(ctx, id)
}

// UpdateClient cambia empresa, nombre y notas (la empresa se crea si no existe).
func (s *Store) UpdateClient(ctx context.Context, id int64, company, name, notes string) (*Client, error) {
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		company, err := ensureCompany(ctx, tx, company, nil, time.Now())
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE clients SET company=nullif($2,''), name=$3, notes=nullif($4,'')
			WHERE id=$1 AND deleted_at IS NULL`, id, company, name, notes)
		if isUniqueViolation(err) {
			return ErrDuplicateClient
		}
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return s.Client(ctx, id)
}

// Client devuelve un cliente vigente (las PCs eliminadas no existen para la consola).
func (s *Store) Client(ctx context.Context, id int64) (*Client, error) {
	return scanClient(s.pool.QueryRow(ctx, `SELECT `+clientCols+` FROM clients c WHERE c.id=$1 AND c.deleted_at IS NULL`, id))
}

// DeleteClient elimina una PC (borrado lógico): deja de aparecer, su nombre queda
// libre y sus instaladores sin usar dejan de servir. Sus sesiones y equipos quedan
// para el historial (los equipos los revoca antes el caso de uso).
func (s *Store) DeleteClient(ctx context.Context, id, operatorID int64, now time.Time) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE clients SET deleted_at=$2, deleted_by=$3 WHERE id=$1 AND deleted_at IS NULL`,
			id, now, operatorID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `DELETE FROM enrollment_tokens WHERE client_id=$1 AND used_at IS NULL`, id)
		return err
	})
}

// ListClients devuelve todos los clientes ordenados por empresa y nombre.
func (s *Store) ListClients(ctx context.Context) ([]*Client, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+clientCols+` FROM clients c WHERE c.deleted_at IS NULL
		ORDER BY lower(coalesce(c.company, '')), lower(c.name) LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Client{}
	for rows.Next() {
		c, err := scanClient(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
