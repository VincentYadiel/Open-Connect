package store

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Marca propia: datos editables (JSON) e imágenes procesadas.

// Asset es una imagen de la marca.
type Asset struct {
	Kind        string
	ContentType string
	Data        []byte
	SHA256      string
	UpdatedAt   time.Time
}

// Branding devuelve el JSON de los datos editables.
func (s *Store) Branding(ctx context.Context) ([]byte, error) {
	var js []byte
	err := s.pool.QueryRow(ctx, `SELECT settings FROM branding WHERE id=1`).Scan(&js)
	if errors.Is(err, pgx.ErrNoRows) {
		return []byte("{}"), nil
	}
	return js, err
}

// SaveBranding guarda los datos editables.
func (s *Store) SaveBranding(ctx context.Context, settings []byte, operatorID int64, now time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO branding (id, settings, updated_at, updated_by) VALUES (1,$1,$2,$3)
		ON CONFLICT (id) DO UPDATE SET settings=$1, updated_at=$2, updated_by=$3`, settings, now, operatorID)
	return err
}

// PutAssets guarda (o reemplaza) varias imágenes juntas.
func (s *Store) PutAssets(ctx context.Context, assets ...Asset) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		for _, a := range assets {
			if _, err := tx.Exec(ctx, `INSERT INTO brand_assets (kind, content_type, data, sha256, updated_at)
				VALUES ($1,$2,$3,$4,$5) ON CONFLICT (kind) DO UPDATE
				SET content_type=$2, data=$3, sha256=$4, updated_at=$5`,
				a.Kind, a.ContentType, a.Data, a.SHA256, a.UpdatedAt); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteAssets borra imágenes (las que no existan se ignoran).
func (s *Store) DeleteAssets(ctx context.Context, kinds ...string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM brand_assets WHERE kind = ANY($1)`, kinds)
	return err
}

// Asset devuelve una imagen.
func (s *Store) Asset(ctx context.Context, kind string) (*Asset, error) {
	a := Asset{Kind: kind}
	err := s.pool.QueryRow(ctx, `SELECT content_type, data, sha256, updated_at FROM brand_assets WHERE kind=$1`, kind).
		Scan(&a.ContentType, &a.Data, &a.SHA256, &a.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &a, err
}

// AssetHashes devuelve el SHA-256 de cada imagen guardada, por tipo.
func (s *Store) AssetHashes(ctx context.Context) (map[string]string, error) {
	rows, err := s.pool.Query(ctx, `SELECT kind, sha256 FROM brand_assets`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var k, h string
		if err := rows.Scan(&k, &h); err != nil {
			return nil, err
		}
		out[k] = h
	}
	return out, rows.Err()
}
