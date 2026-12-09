package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Errores de las empresas.
var (
	ErrDuplicateCompany = errors.New("ya existe una empresa con ese nombre")
	ErrCompanyNotEmpty  = errors.New("la empresa todavía tiene PCs: muévelas o elimínalas antes")
)

// Company es una empresa (el negocio del cliente): agrupa sus PCs. Cada PC está en
// una sola empresa o en ninguna.
type Company struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	PCs       int       `json:"pcs"` // PCs vigentes (sin las eliminadas)
}

const companyCols = `k.id, k.name, k.created_at,
	(SELECT count(*) FROM clients c WHERE c.company = k.name AND c.deleted_at IS NULL)`

func scanCompany(row pgx.Row) (*Company, error) {
	var c Company
	err := row.Scan(&c.ID, &c.Name, &c.CreatedAt, &c.PCs)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

// querier es lo común de pgxpool.Pool y pgx.Tx.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ensureCompany devuelve el nombre de la empresa tal como está guardado («acme» →
// «Acme») y la crea si no existe. "" es sin empresa.
func ensureCompany(ctx context.Context, q querier, name string, operatorID *int64, now time.Time) (string, error) {
	if name == "" {
		return "", nil
	}
	var out string
	err := q.QueryRow(ctx, `WITH ins AS (
			INSERT INTO companies (name, created_by, created_at) VALUES ($1,$2,$3)
			ON CONFLICT ((lower(name))) DO NOTHING RETURNING name)
		SELECT name FROM ins UNION ALL SELECT name FROM companies WHERE lower(name) = lower($1) LIMIT 1`,
		name, operatorID, now).Scan(&out)
	return out, err
}

// CreateCompany crea una empresa vacía.
func (s *Store) CreateCompany(ctx context.Context, name string, operatorID int64, now time.Time) (*Company, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO companies (name, created_by, created_at) VALUES ($1,$2,$3) RETURNING id`,
		name, operatorID, now).Scan(&id)
	if isUniqueViolation(err) {
		return nil, ErrDuplicateCompany
	}
	if err != nil {
		return nil, err
	}
	return s.Company(ctx, id)
}

// Company devuelve una empresa.
func (s *Store) Company(ctx context.Context, id int64) (*Company, error) {
	return scanCompany(s.pool.QueryRow(ctx, `SELECT `+companyCols+` FROM companies k WHERE k.id=$1`, id))
}

// ListCompanies devuelve las empresas por nombre.
func (s *Store) ListCompanies(ctx context.Context) ([]*Company, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+companyCols+` FROM companies k ORDER BY lower(k.name) LIMIT 5000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Company{}
	for rows.Next() {
		c, err := scanCompany(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// RenameCompany cambia el nombre: sus PCs, instaladores y códigos lo siguen solos.
// Devuelve también el nombre anterior.
func (s *Store) RenameCompany(ctx context.Context, id int64, name string) (*Company, string, error) {
	var old string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT name FROM companies WHERE id=$1 FOR UPDATE`, id).Scan(&old)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE companies SET name=$2 WHERE id=$1`, id, name)
		if isUniqueViolation(err) {
			return ErrDuplicateCompany
		}
		return err
	})
	if err != nil {
		return nil, "", err
	}
	c, err := s.Company(ctx, id)
	return c, old, err
}

// DeleteCompany borra una empresa sin PCs vigentes. Lo que quedara apuntándola (PCs
// eliminadas, códigos o instaladores sin usar) queda sin empresa. Devuelve su nombre.
func (s *Store) DeleteCompany(ctx context.Context, id int64) (string, error) {
	var name string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `SELECT name FROM companies WHERE id=$1 FOR UPDATE`, id).Scan(&name)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		var pcs int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM clients WHERE company=$1 AND deleted_at IS NULL`, name).Scan(&pcs); err != nil {
			return err
		}
		if pcs > 0 {
			return ErrCompanyNotEmpty
		}
		_, err = tx.Exec(ctx, `DELETE FROM companies WHERE id=$1`, id)
		return err
	})
	return name, err
}

// MoveClients pasa PCs vigentes a una empresa (nil = sin empresa), todas o ninguna.
// Devuelve el nombre de la empresa de destino ("" = sin empresa). ErrNotFound si
// alguna PC o la empresa no existen; ErrDuplicateClient si en el destino ya hay una
// PC con el mismo nombre.
func (s *Store) MoveClients(ctx context.Context, ids []int64, companyID *int64) (string, error) {
	var name string
	err := s.inTx(ctx, func(tx pgx.Tx) error {
		if companyID != nil {
			err := tx.QueryRow(ctx, `SELECT name FROM companies WHERE id=$1 FOR SHARE`, *companyID).Scan(&name)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
		}
		tag, err := tx.Exec(ctx, `UPDATE clients SET company=nullif($2,'') WHERE id = ANY($1) AND deleted_at IS NULL`, ids, name)
		if isUniqueViolation(err) {
			return ErrDuplicateClient
		}
		if err != nil {
			return err
		}
		if int(tag.RowsAffected()) != len(ids) {
			return ErrNotFound
		}
		return nil
	})
	return name, err
}
