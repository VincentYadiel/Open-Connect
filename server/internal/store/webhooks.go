package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Webhook es un destino de avisos. OperatorID nil = general (de los administradores).
type Webhook struct {
	ID          int64      `json:"id"`
	OperatorID  *int64     `json:"-"`
	Name        string     `json:"name"`
	Kind        string     `json:"kind"`
	Lang        string     `json:"lang"` // idioma de los avisos: es o en
	URLEnc      []byte     `json:"-"`
	URLHint     string     `json:"url_hint"`
	CreatedAt   time.Time  `json:"created_at"`
	LastOKAt    *time.Time `json:"last_ok_at,omitempty"`
	LastError   *string    `json:"last_error,omitempty"`
	LastErrorAt *time.Time `json:"last_error_at,omitempty"`
}

const webhookCols = `id, operator_id, name, kind, lang, url_enc, url_hint, created_at, last_ok_at, last_error, last_error_at`

func scanWebhook(row pgx.Row) (*Webhook, error) {
	var w Webhook
	err := row.Scan(&w.ID, &w.OperatorID, &w.Name, &w.Kind, &w.Lang, &w.URLEnc, &w.URLHint, &w.CreatedAt, &w.LastOKAt, &w.LastError, &w.LastErrorAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &w, err
}

// ListWebhooks devuelve los webhooks generales (operatorID nil) o el del usuario.
func (s *Store) ListWebhooks(ctx context.Context, operatorID *int64) ([]*Webhook, error) {
	q := `SELECT ` + webhookCols + ` FROM webhooks WHERE operator_id IS NULL ORDER BY id`
	args := []any{}
	if operatorID != nil {
		q = `SELECT ` + webhookCols + ` FROM webhooks WHERE operator_id = $1 ORDER BY id`
		args = append(args, *operatorID)
	}
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Webhook{}
	for rows.Next() {
		w, err := scanWebhook(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// Webhook devuelve un webhook por id.
func (s *Store) Webhook(ctx context.Context, id int64) (*Webhook, error) {
	return scanWebhook(s.pool.QueryRow(ctx, `SELECT `+webhookCols+` FROM webhooks WHERE id=$1`, id))
}

// AddWebhook agrega un webhook general.
func (s *Store) AddWebhook(ctx context.Context, name, kind, lang string, urlEnc []byte, hint string, now time.Time) (*Webhook, error) {
	return scanWebhook(s.pool.QueryRow(ctx, `INSERT INTO webhooks (name, kind, url_enc, url_hint, created_at, lang)
		VALUES ($1,$2,$3,$4,$5,$6) RETURNING `+webhookCols, name, kind, urlEnc, hint, now, lang))
}

// SetUserWebhook pone (o reemplaza) el webhook propio de un usuario.
func (s *Store) SetUserWebhook(ctx context.Context, operatorID int64, kind, lang string, urlEnc []byte, hint string, now time.Time) (*Webhook, error) {
	return scanWebhook(s.pool.QueryRow(ctx, `INSERT INTO webhooks (operator_id, name, kind, url_enc, url_hint, created_at, lang)
		VALUES ($1,'Mis avisos',$2,$3,$4,$5,$6)
		ON CONFLICT (operator_id) WHERE operator_id IS NOT NULL DO UPDATE
		SET kind=$2, url_enc=$3, url_hint=$4, created_at=$5, lang=$6, last_ok_at=NULL, last_error=NULL, last_error_at=NULL
		RETURNING `+webhookCols, operatorID, kind, urlEnc, hint, now, lang))
}

// SetWebhookLang cambia el idioma de un webhook general (operatorID nil) o del propio
// de un usuario.
func (s *Store) SetWebhookLang(ctx context.Context, id int64, operatorID *int64, lang string) (*Webhook, error) {
	if operatorID == nil {
		return scanWebhook(s.pool.QueryRow(ctx, `UPDATE webhooks SET lang=$2 WHERE id=$1 AND operator_id IS NULL
			RETURNING `+webhookCols, id, lang))
	}
	return scanWebhook(s.pool.QueryRow(ctx, `UPDATE webhooks SET lang=$2 WHERE operator_id=$1
		RETURNING `+webhookCols, *operatorID, lang))
}

// DeleteWebhook borra un webhook general (operatorID nil) o el del usuario.
func (s *Store) DeleteWebhook(ctx context.Context, id int64, operatorID *int64) error {
	var tagErr error
	var n int64
	if operatorID == nil {
		tag, err := s.pool.Exec(ctx, `DELETE FROM webhooks WHERE id=$1 AND operator_id IS NULL`, id)
		n, tagErr = tag.RowsAffected(), err
	} else {
		tag, err := s.pool.Exec(ctx, `DELETE FROM webhooks WHERE operator_id=$1`, *operatorID)
		n, tagErr = tag.RowsAffected(), err
	}
	if tagErr == nil && n == 0 {
		return ErrNotFound
	}
	return tagErr
}

// SetWebhookResult anota el resultado del último envío.
func (s *Store) SetWebhookResult(ctx context.Context, id int64, errText string, now time.Time) error {
	if errText == "" {
		_, err := s.pool.Exec(ctx, `UPDATE webhooks SET last_ok_at=$2, last_error=NULL, last_error_at=NULL WHERE id=$1`, id, now)
		return err
	}
	if len(errText) > 200 {
		errText = errText[:200]
	}
	_, err := s.pool.Exec(ctx, `UPDATE webhooks SET last_error=$2, last_error_at=$3 WHERE id=$1`, id, errText, now)
	return err
}

// LoginKnown dice si el usuario ya había entrado con ese navegador y desde esa red,
// y si tiene algún origen guardado (si no, es su primer inicio de sesión).
func (s *Store) LoginKnown(ctx context.Context, operatorID int64, browser, network string) (browserKnown, networkKnown, seen bool, err error) {
	err = s.pool.QueryRow(ctx, `SELECT
		EXISTS (SELECT 1 FROM operator_login_origins WHERE operator_id=$1 AND kind='browser' AND value=$2),
		EXISTS (SELECT 1 FROM operator_login_origins WHERE operator_id=$1 AND kind='network' AND value=$3),
		EXISTS (SELECT 1 FROM operator_login_origins WHERE operator_id=$1)`, operatorID, browser, network).
		Scan(&browserKnown, &networkKnown, &seen)
	return
}

// RememberLogin guarda (o refresca) el navegador y la red de un inicio de sesión.
func (s *Store) RememberLogin(ctx context.Context, operatorID int64, browser, network string, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO operator_login_origins (operator_id, kind, value, first_seen, last_seen)
		VALUES ($1,'browser',$2,$4,$4), ($1,'network',$3,$4,$4)
		ON CONFLICT (operator_id, kind, value) DO UPDATE SET last_seen=$4`, operatorID, browser, network, now)
	return err
}
