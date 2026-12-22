package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"soporte/server/internal/db"
)

// Manifest describe el contenido de un respaldo.
type Manifest struct {
	Format        int      `json:"format"`         // 1
	SchemaVersion int64    `json:"schema_version"` // última migración aplicada
	AppVersion    string   `json:"app_version"`    // versión del servidor que lo hizo
	PublicHost    string   `json:"public_host"`
	Tables        []string `json:"tables"` // en orden de carga (padres antes que hijos)
}

// Secrets son los secretos del servidor que van en el respaldo (sin ellos, los datos
// cifrados de la base y las PCs instaladas no sirven en un servidor nuevo).
type Secrets struct {
	Pepper           []byte `json:"pepper"`
	TOTPEncKey       []byte `json:"totp_enc_key"`
	UpdateSigningKey []byte `json:"update_signing_key,omitempty"`
}

func quoteIdent(s string) string { return pgx.Identifier{s}.Sanitize() }

// tablesInOrder: las tablas de la base (sin la de goose) con los padres antes que los
// hijos según las claves foráneas.
func tablesInOrder(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}) ([]string, error) {
	rows, err := q.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'`)
	if err != nil {
		return nil, err
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	sort.Strings(tables)
	rows, err = q.Query(ctx, `SELECT c.conrelid::regclass::text, c.confrelid::regclass::text FROM pg_constraint c
		WHERE c.contype = 'f' AND c.connamespace = 'public'::regnamespace`)
	if err != nil {
		return nil, err
	}
	deps := map[string][]string{}
	for rows.Next() {
		var child, parent string
		if err := rows.Scan(&child, &parent); err != nil {
			rows.Close()
			return nil, err
		}
		child, parent = strings.Trim(child, `"`), strings.Trim(parent, `"`)
		if child != parent {
			deps[child] = append(deps[child], parent)
		}
	}
	rows.Close()
	var out []string
	state := map[string]int{} // 1 visitando, 2 hecho
	var visit func(t string) error
	visit = func(t string) error {
		switch state[t] {
		case 1:
			return fmt.Errorf("ciclo de claves foráneas en %s", t)
		case 2:
			return nil
		}
		state[t] = 1
		for _, p := range deps[t] {
			if err := visit(p); err != nil {
				return err
			}
		}
		state[t] = 2
		out = append(out, t)
		return nil
	}
	for _, t := range tables {
		if err := visit(t); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// Dump copia la base (cada tabla en formato binario de COPY, ordenada por su clave
// primaria) en una foto coherente.
func Dump(ctx context.Context, pool *pgxpool.Pool, appVersion, publicHost string, secrets Secrets) (Files, error) {
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Release()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	var version int64
	if err := tx.QueryRow(ctx, `SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&version); err != nil {
		return nil, err
	}
	tables, err := tablesInOrder(ctx, tx)
	if err != nil {
		return nil, err
	}
	files := Files{}
	for _, t := range tables {
		rows, err := tx.Query(ctx, `SELECT a.attname FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid
			AND a.attnum = ANY(i.indkey) WHERE i.indrelid = $1::regclass AND i.indisprimary
			ORDER BY array_position(i.indkey, a.attnum)`, quoteIdent(t))
		if err != nil {
			return nil, err
		}
		pk, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		order := ""
		if len(pk) > 0 {
			cols := make([]string, len(pk))
			for i, c := range pk {
				cols[i] = quoteIdent(c)
			}
			order = " ORDER BY " + strings.Join(cols, ", ")
		}
		var buf bytes.Buffer
		sql := fmt.Sprintf(`COPY (SELECT * FROM %s%s) TO STDOUT WITH (FORMAT binary)`, quoteIdent(t), order)
		if _, err := tx.Conn().PgConn().CopyTo(ctx, &buf, sql); err != nil {
			return nil, fmt.Errorf("%s: %w", t, err)
		}
		files["db/"+t] = buf.Bytes()
	}
	m, _ := json.Marshal(Manifest{Format: 1, SchemaVersion: version, AppVersion: appVersion, PublicHost: publicHost, Tables: tables})
	files["manifest.json"] = m
	s, _ := json.Marshal(secrets)
	files["secrets.json"] = s
	return files, nil
}

// Read separa el manifiesto y los secretos de un respaldo ya descifrado.
func Read(files Files) (*Manifest, *Secrets, error) {
	var m Manifest
	var s Secrets
	if json.Unmarshal(files["manifest.json"], &m) != nil || m.Format != 1 || m.SchemaVersion <= 0 {
		return nil, nil, errors.New("respaldo sin manifiesto válido")
	}
	if json.Unmarshal(files["secrets.json"], &s) != nil || len(s.Pepper) == 0 || len(s.TOTPEncKey) == 0 {
		return nil, nil, errors.New("respaldo sin secretos")
	}
	for _, t := range m.Tables {
		if _, ok := files["db/"+t]; !ok {
			return nil, nil, fmt.Errorf("al respaldo le falta la tabla %s", t)
		}
	}
	return &m, &s, nil
}

// ErrNewer: el respaldo es de un servidor más nuevo que este.
var ErrNewer = errors.New("el respaldo es de una versión más nueva del servidor: actualiza el servidor antes de restaurarlo")

// Restore reemplaza la base por la del respaldo: borra las tablas, arma el esquema de la
// versión del respaldo, carga los datos (en una transacción), ajusta las secuencias y
// aplica las migraciones que falten. Nadie más tiene que estar usando la base.
func Restore(ctx context.Context, pool *pgxpool.Pool, files Files) error {
	m, _, err := Read(files)
	if err != nil {
		return err
	}
	latest, err := db.LatestVersion()
	if err != nil {
		return err
	}
	if m.SchemaVersion > latest {
		return ErrNewer
	}
	// Borrar todo lo que hay (solo tablas: las migraciones no crean otra cosa).
	rows, err := pool.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public'`)
	if err != nil {
		return err
	}
	all, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	if len(all) > 0 {
		q := make([]string, len(all))
		for i, t := range all {
			q[i] = quoteIdent(t)
		}
		if _, err := pool.Exec(ctx, `DROP TABLE IF EXISTS `+strings.Join(q, ", ")+` CASCADE`); err != nil {
			return fmt.Errorf("borrar las tablas: %w", err)
		}
	}
	if err := db.MigrateTo(ctx, pool, m.SchemaVersion); err != nil {
		return fmt.Errorf("armar el esquema %d: %w", m.SchemaVersion, err)
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	// Algunas migraciones dejan filas iniciales (la marca, por ejemplo): se vacía todo
	// antes de cargar lo del respaldo.
	if len(m.Tables) > 0 {
		q := make([]string, len(m.Tables))
		for i, t := range m.Tables {
			q[i] = quoteIdent(t)
		}
		if _, err := tx.Exec(ctx, `TRUNCATE `+strings.Join(q, ", ")+` CASCADE`); err != nil {
			return fmt.Errorf("vaciar las tablas: %w", err)
		}
	}
	for _, t := range m.Tables {
		sql := fmt.Sprintf(`COPY %s FROM STDIN WITH (FORMAT binary)`, quoteIdent(t))
		if _, err := tx.Conn().PgConn().CopyFrom(ctx, bytes.NewReader(files["db/"+t]), sql); err != nil {
			return fmt.Errorf("cargar %s: %w", t, err)
		}
	}
	// Las secuencias siguen después del mayor id cargado.
	rows, err = tx.Query(ctx, `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND table_name <> 'goose_db_version'
		AND (column_default LIKE 'nextval(%' OR is_identity = 'YES')`)
	if err != nil {
		return err
	}
	type col struct{ t, c string }
	var cols []col
	for rows.Next() {
		var x col
		if err := rows.Scan(&x.t, &x.c); err != nil {
			rows.Close()
			return err
		}
		cols = append(cols, x)
	}
	rows.Close()
	for _, x := range cols {
		sql := fmt.Sprintf(`SELECT setval(pg_get_serial_sequence($1, $2), coalesce(max(%s), 0) + 1, false) FROM %s`,
			quoteIdent(x.c), quoteIdent(x.t))
		if _, err := tx.Exec(ctx, sql, quoteIdent(x.t), x.c); err != nil {
			return fmt.Errorf("secuencia de %s.%s: %w", x.t, x.c, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	return db.Migrate(ctx, pool)
}
