package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ErrInstallerClosed: el instalador existe, pero venció o llegó a su límite de PCs.
var ErrInstallerClosed = errors.New("el instalador venció o llegó a su límite de PCs")

// Installer es un instalador reutilizable de una empresa.
type Installer struct {
	ID          int64      `json:"id"`
	Company     string     `json:"company"`
	TokenSealed []byte     `json:"-"`
	CreatedBy   string     `json:"created_by"`
	CreatedAt   time.Time  `json:"created_at"`
	ExpiresAt   *time.Time `json:"expires_at"` // null: no vence
	MaxUses     *int       `json:"max_uses"`   // null: sin límite
	Uses        int        `json:"uses"`       // PCs instaladas con él
	LastUsedAt  *time.Time `json:"last_used_at"`
}

// Open dice si todavía sirve para agregar PCs.
func (i *Installer) Open(now time.Time) bool {
	return (i.ExpiresAt == nil || i.ExpiresAt.After(now)) && (i.MaxUses == nil || i.Uses < *i.MaxUses)
}

const installerSelect = `SELECT i.id, i.company, i.token_sealed, coalesce(nullif(o.display_name, ''), o.username), i.created_at,
	i.expires_at, i.max_uses, i.uses, i.last_used_at FROM company_installers i JOIN operators o ON o.id = i.created_by`

func scanInstaller(row pgx.Row) (*Installer, error) {
	var i Installer
	err := row.Scan(&i.ID, &i.Company, &i.TokenSealed, &i.CreatedBy, &i.CreatedAt, &i.ExpiresAt, &i.MaxUses, &i.Uses, &i.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &i, err
}

// CreateInstaller guarda un instalador para la empresa companyID (ErrNotFound si no existe).
func (s *Store) CreateInstaller(ctx context.Context, companyID int64, tokenHash, tokenSealed []byte, operatorID int64, now time.Time,
	expires *time.Time, maxUses *int) (*Installer, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `INSERT INTO company_installers (company, token_hash, token_sealed, created_by, created_at, expires_at, max_uses)
		SELECT name, $2, $3, $4, $5, $6, $7 FROM companies WHERE id=$1 RETURNING id`,
		companyID, tokenHash, tokenSealed, operatorID, now, expires, maxUses).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return s.Installer(ctx, id)
}

// Installer devuelve un instalador por id.
func (s *Store) Installer(ctx context.Context, id int64) (*Installer, error) {
	return scanInstaller(s.pool.QueryRow(ctx, installerSelect+` WHERE i.id=$1`, id))
}

// InstallerByToken devuelve el instalador de un token (aunque ya no sirva).
func (s *Store) InstallerByToken(ctx context.Context, tokenHash []byte) (*Installer, error) {
	return scanInstaller(s.pool.QueryRow(ctx, installerSelect+` WHERE i.token_hash=$1`, tokenHash))
}

// ListInstallers devuelve los instaladores de una empresa, los nuevos primero.
func (s *Store) ListInstallers(ctx context.Context, companyID int64) ([]*Installer, error) {
	rows, err := s.pool.Query(ctx, installerSelect+` JOIN companies k ON k.name = i.company WHERE k.id=$1 ORDER BY i.id DESC LIMIT 200`, companyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Installer{}
	for rows.Next() {
		i, err := scanInstaller(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// DeleteInstaller anula un instalador: las PCs ya instaladas siguen igual.
func (s *Store) DeleteInstaller(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM company_installers WHERE id=$1`, id)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// installerClient elige la PC para un equipo que se inscribe con un instalador de
// empresa. El archivo puede circular, así que el nombre de Windows no prueba nada:
//   - si el equipo demostró ser prev (firmó con su clave anterior) y esa PC sigue en la
//     empresa, vuelve a la suya (same: no cuenta contra el límite);
//   - si no, va a la PC con su nombre solo si no tiene un equipo vigente; si lo tiene,
//     entra aparte como «NOMBRE (2)» y no desplaza a nadie.
func installerClient(ctx context.Context, tx pgx.Tx, in EnrollInput, company string, opID int64, room bool, now time.Time, replaced *[]string) (id int64, same bool, err error) {
	if in.PrevDevice != "" {
		err := tx.QueryRow(ctx, `SELECT c.id FROM devices d JOIN clients c ON c.id = d.client_id
			WHERE d.id=$1 AND c.company=$2 AND c.deleted_at IS NULL`, in.PrevDevice, company).Scan(&id)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, err
		}
		same = err == nil
	}
	if !same && !room {
		return 0, false, ErrInstallerClosed
	}
	if in.PrevDevice != "" {
		// La instalación anterior de esta misma máquina deja de valer (su clave se borra).
		var old string
		err := tx.QueryRow(ctx, `UPDATE devices SET revoked_at=$2 WHERE id=$1 AND revoked_at IS NULL RETURNING id::text`, in.PrevDevice, now).Scan(&old)
		if err == nil {
			*replaced = append(*replaced, old)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, err
		}
	}
	if same {
		return id, true, nil
	}
	for n := 1; n <= 200; n++ {
		name := in.Hostname
		if n > 1 {
			name = fmt.Sprintf("%s (%d)", in.Hostname, n)
		}
		err := tx.QueryRow(ctx, `INSERT INTO clients (company, name, created_by, created_at) VALUES ($1,$2,$3,$4)
			ON CONFLICT (lower(coalesce(company, '')), lower(name)) WHERE deleted_at IS NULL DO NOTHING RETURNING id`,
			company, name, opID, now).Scan(&id)
		if err == nil {
			return id, false, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return 0, false, err
		}
		// Ya hay una PC con ese nombre: sirve solo si no tiene un equipo vigente.
		err = tx.QueryRow(ctx, `SELECT id FROM clients WHERE company=$1 AND lower(name)=lower($2) AND deleted_at IS NULL FOR UPDATE`, company, name).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return 0, false, err
		}
		var busy bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM devices WHERE client_id=$1 AND revoked_at IS NULL)`, id).Scan(&busy); err != nil {
			return 0, false, err
		}
		if !busy {
			return id, false, nil
		}
	}
	return 0, false, errors.New("demasiadas PCs con el mismo nombre")
}
