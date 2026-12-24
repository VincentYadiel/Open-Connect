package store

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

// Errores de los equipos inscritos.
var (
	ErrDuplicateKey  = errors.New("la clave del equipo ya está inscrita")
	ErrDeviceRevoked = errors.New("el equipo fue revocado")
)

// Device es un equipo con acceso desatendido.
type Device struct {
	ID            string     `json:"id"`
	ClientID      int64      `json:"client_id"`
	ClientName    string     `json:"client_name"`
	ClientCompany *string    `json:"client_company,omitempty"`
	PublicKey     []byte     `json:"-"`
	Hostname      string     `json:"hostname"`
	WinUser       *string    `json:"win_user,omitempty"`
	AgentVersion  *string    `json:"agent_version,omitempty"`
	EnrolledAt    time.Time  `json:"enrolled_at"`
	LastSeenAt    *time.Time `json:"last_seen_at,omitempty"`
	LastIP        *string    `json:"last_ip,omitempty"`
	RevokedAt     *time.Time `json:"revoked_at,omitempty"`
	// LiveSessionID es la sesión de control en curso (conectada o esperando al equipo).
	LiveSessionID *string `json:"live_session_id,omitempty"`
	// LastHost: nombre del servidor por el que se conectó la última vez.
	LastHost string `json:"last_host,omitempty"`
	// Inventory: el último inventario (JSON ya validado) y cuándo llegó.
	Inventory   json.RawMessage `json:"inventory,omitempty"`
	InventoryAt *time.Time      `json:"inventory_at,omitempty"`
}

const deviceCols = `d.id::text, d.client_id, c.name, c.company, d.public_key, d.hostname, d.win_user, d.agent_version,
	d.enrolled_at, d.last_seen_at, d.last_ip, d.revoked_at,
	(SELECT s.id::text FROM support_sessions s WHERE s.device_id = d.id
		AND s.state IN ('redeemed','agent_connected','consented','active') ORDER BY s.created_at DESC LIMIT 1),
	coalesce(d.last_host, ''), d.inventory, d.inventory_at`

const deviceFrom = ` FROM devices d JOIN clients c ON c.id = d.client_id`

func scanDevice(row pgx.Row) (*Device, error) {
	var d Device
	err := row.Scan(&d.ID, &d.ClientID, &d.ClientName, &d.ClientCompany, &d.PublicKey, &d.Hostname, &d.WinUser,
		&d.AgentVersion, &d.EnrolledAt, &d.LastSeenAt, &d.LastIP, &d.RevokedAt, &d.LiveSessionID, &d.LastHost,
		&d.Inventory, &d.InventoryAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

// CreateEnrollment guarda un token de inscripción (como hash) para un cliente.
func (s *Store) CreateEnrollment(ctx context.Context, tokenHash []byte, clientID, operatorID int64, now, expires time.Time) error {
	_, err := s.pool.Exec(ctx, `INSERT INTO enrollment_tokens (token_hash, client_id, created_by, created_at, expires_at)
		VALUES ($1,$2,$3,$4,$5)`, tokenHash, clientID, operatorID, now, expires)
	return err
}

// CreateCompanyEnrollment guarda un token de inscripción (como hash) para una empresa
// (vacía = sin empresa): el equipo se inscribe en la PC con su propio nombre.
// sessionID (opcional) es la sesión con código que viaja en el mismo programa.
// La empresa se crea si no existe.
func (s *Store) CreateCompanyEnrollment(ctx context.Context, tokenHash []byte, company, sessionID string, operatorID int64, now, expires time.Time) error {
	return s.inTx(ctx, func(tx pgx.Tx) error {
		company, err := ensureCompany(ctx, tx, company, &operatorID, now)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO enrollment_tokens (token_hash, company, by_hostname, created_by, created_at, expires_at, session_id)
			VALUES ($1,nullif($2,''),true,$3,$4,$5,nullif($6,'')::uuid)`, tokenHash, company, operatorID, now, expires, sessionID)
		return err
	})
}

// TakeHandoffSession entrega al servicio del equipo la sesión con código que vino en
// el mismo programa: si sigue esperando al agente (ticket sin usar y vigente), gasta
// el ticket y crea un token WS para el auxiliar del servicio. ErrNotFound si no hay.
func (s *Store) TakeHandoffSession(ctx context.Context, deviceID string, now time.Time, wsHash []byte, wsExpires time.Time) (*SupportSession, error) {
	var out *SupportSession
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `UPDATE agent_tickets t SET used_at=$2
			FROM support_sessions s
			WHERE t.session_id = s.id AND s.device_id = $1 AND s.state = 'redeemed' AND s.code_hmac IS NOT NULL
				AND t.used_at IS NULL AND t.expires_at > $2
			RETURNING s.id::text`, deviceID, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE support_sessions s SET agent_hostname=d.hostname, agent_username=d.win_user
			FROM devices d WHERE s.id=$1 AND d.id=$2`, id, deviceID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO ws_tokens (token_hash, session_id, created_at, expires_at) VALUES ($1,$2,$3,$4)`,
			wsHash, id, now, wsExpires); err != nil {
			return err
		}
		out, err = scanSession(tx.QueryRow(ctx, `SELECT `+sessionCols+` FROM support_sessions WHERE id=$1`, id))
		return err
	})
	return out, err
}

// EnrollInput son los datos que manda el equipo al inscribirse.
type EnrollInput struct {
	TokenHash []byte
	PublicKey []byte
	Hostname  string
	WinUser   string
	Version   string
	IP        string
	// PrevDevice: el equipo anterior de esta misma máquina, ya demostrado con su clave
	// ("" si no). Solo lo usan los instaladores de empresa.
	PrevDevice string
}

// EnrollResult es el equipo inscrito, quién generó el instalador, los equipos que
// reemplaza y, si fue uno de empresa, el instalador.
type EnrollResult struct {
	Device      *Device
	OperatorID  int64
	Replaced    []string
	InstallerID int64
}

// Enroll usa el token (un solo uso, sin vencer) y crea el equipo. Con un token por
// empresa, el equipo va a la PC de esa empresa con su hostname (se crea si no existe)
// y las inscripciones anteriores de esa misma PC con ese hostname quedan revocadas
// (es una reinstalación). Con un instalador de empresa (reutilizable), ver
// installerClient. ErrInstallerClosed si venció o llegó a su límite.
func (s *Store) Enroll(ctx context.Context, in EnrollInput, now time.Time) (*EnrollResult, error) {
	var dev *Device
	var opID, installerID int64
	var replaced []string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var tokID int64
		var clientID *int64
		var company *string
		var byHost bool
		var sessionID *string
		err := tx.QueryRow(ctx, `UPDATE enrollment_tokens SET used_at=$2
			WHERE token_hash=$1 AND used_at IS NULL AND expires_at > $2
			RETURNING id, client_id, company, by_hostname, created_by, session_id::text`, in.TokenHash, now).
			Scan(&tokID, &clientID, &company, &byHost, &opID, &sessionID)
		if errors.Is(err, pgx.ErrNoRows) {
			var name string
			var alive, room, same bool
			err := tx.QueryRow(ctx, `SELECT id, company, created_by, expires_at IS NULL OR expires_at > $2, max_uses IS NULL OR uses < max_uses
				FROM company_installers WHERE token_hash=$1 FOR UPDATE`, in.TokenHash, now).Scan(&installerID, &name, &opID, &alive, &room)
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			if !alive {
				return ErrInstallerClosed
			}
			var id int64
			if id, same, err = installerClient(ctx, tx, in, name, opID, room, now, &replaced); err != nil {
				return err
			}
			clientID = &id
			if _, err := tx.Exec(ctx, `UPDATE company_installers SET last_used_at=$2, uses = uses + CASE WHEN $3 THEN 0 ELSE 1 END WHERE id=$1`,
				installerID, now, same); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		// Programa del código para una PC ya elegida: el equipo queda en esa PC (con
		// el nombre que le puso el técnico), no en otra entrada con el hostname.
		if byHost && sessionID != nil {
			var sc *int64
			err := tx.QueryRow(ctx, `SELECT s.client_id FROM support_sessions s
				LEFT JOIN clients c ON c.id = s.client_id
				WHERE s.id=$1 AND c.deleted_at IS NULL`, *sessionID).Scan(&sc)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return err
			}
			if sc != nil {
				clientID, byHost = sc, false
				if err := revokeSameHost(ctx, tx, *sc, in.Hostname, now, &replaced); err != nil {
					return err
				}
			}
		}
		if byHost {
			var id int64
			err = tx.QueryRow(ctx, `INSERT INTO clients (company, name, created_by, created_at) VALUES ($1,$2,$3,$4)
				ON CONFLICT (lower(coalesce(company, '')), lower(name)) WHERE deleted_at IS NULL
				DO UPDATE SET name = clients.name
				RETURNING id`, company, in.Hostname, opID, now).Scan(&id)
			if err != nil {
				return err
			}
			clientID = &id
			if err := revokeSameHost(ctx, tx, id, in.Hostname, now, &replaced); err != nil {
				return err
			}
		}
		var id string
		err = tx.QueryRow(ctx, `INSERT INTO devices (client_id, public_key, hostname, win_user, agent_version, enrolled_by, enrolled_at, last_ip)
			VALUES ($1,$2,$3,nullif($4,''),nullif($5,''),$6,$7,nullif($8,'')) RETURNING id::text`,
			*clientID, in.PublicKey, in.Hostname, in.WinUser, in.Version, opID, now, in.IP).Scan(&id)
		if isUniqueViolation(err) {
			return ErrDuplicateKey
		}
		if err != nil {
			return err
		}
		if tokID != 0 {
			if _, err := tx.Exec(ctx, `UPDATE enrollment_tokens SET device_id=$2 WHERE id=$1`, tokID, id); err != nil {
				return err
			}
		}
		// La sesión con código del mismo programa pasa a ser de este equipo: la
		// atenderá el servicio en cuanto se conecte (ver TakeHandoffSession). Si se
		// creó sin PC (solo con la empresa), queda en el historial de la PC nueva.
		if sessionID != nil {
			if _, err := tx.Exec(ctx, `UPDATE support_sessions SET device_id=$2, client_id=coalesce(client_id, $3)
				WHERE id=$1 AND state='redeemed' AND device_id IS NULL AND code_hmac IS NOT NULL`, *sessionID, id, *clientID); err != nil {
				return err
			}
		}
		dev, err = scanDevice(tx.QueryRow(ctx, `SELECT `+deviceCols+deviceFrom+` WHERE d.id=$1`, id))
		return err
	})
	if err != nil {
		return nil, err
	}
	return &EnrollResult{Device: dev, OperatorID: opID, Replaced: replaced, InstallerID: installerID}, nil
}

// revokeSameHost revoca las inscripciones anteriores de esa PC con ese hostname (es
// una reinstalación) y las agrega a replaced.
func revokeSameHost(ctx context.Context, tx pgx.Tx, clientID int64, hostname string, now time.Time, replaced *[]string) error {
	rows, err := tx.Query(ctx, `UPDATE devices SET revoked_at=$3
		WHERE client_id=$1 AND lower(hostname)=lower($2) AND revoked_at IS NULL RETURNING id::text`, clientID, hostname, now)
	if err != nil {
		return err
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	*replaced = append(*replaced, ids...)
	return nil
}

// Device devuelve un equipo (aunque esté revocado).
func (s *Store) Device(ctx context.Context, id string) (*Device, error) {
	if !looksLikeUUID(id) {
		return nil, ErrNotFound
	}
	return scanDevice(s.pool.QueryRow(ctx, `SELECT `+deviceCols+deviceFrom+` WHERE d.id=$1`, id))
}

// ListDevices devuelve los equipos, opcionalmente de un solo cliente. Los revocados van al final.
func (s *Store) ListDevices(ctx context.Context, clientID *int64) ([]*Device, error) {
	// Los equipos de PCs eliminadas no aparecen (quedan para el historial).
	q := `SELECT ` + deviceCols + deviceFrom + ` WHERE c.deleted_at IS NULL`
	var args []any
	if clientID != nil {
		q += ` AND d.client_id = $1`
		args = append(args, *clientID)
	}
	q += ` ORDER BY d.revoked_at IS NOT NULL, lower(d.hostname)`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// TouchDevice anota la última conexión del equipo y lo que reporta (usuario, versión).
func (s *Store) TouchDevice(ctx context.Context, id string, now time.Time, ip, winUser, version string) error {
	_, err := s.pool.Exec(ctx, `UPDATE devices SET last_seen_at=$2, last_ip=coalesce(nullif($3,''), last_ip),
		win_user=nullif($4,''), agent_version=coalesce(nullif($5,''), agent_version) WHERE id=$1`, id, now, ip, winUser, version)
	return err
}

// RevokeDevice revoca un equipo: su clave deja de valer.
func (s *Store) RevokeDevice(ctx context.Context, id string, now time.Time) error {
	if !looksLikeUUID(id) {
		return ErrNotFound
	}
	tag, err := s.pool.Exec(ctx, `UPDATE devices SET revoked_at=$2 WHERE id=$1 AND revoked_at IS NULL`, id, now)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// CreateDeviceSession crea una sesión de control para un equipo inscrito, ya en estado
// `redeemed` (no hay código), con su token WS (como hash). Las sesiones que esperaban al
// equipo y nunca se conectaron se cierran antes.
func (s *Store) CreateDeviceSession(ctx context.Context, deviceID string, operatorID int64, now time.Time, wsHash []byte, wsExpires time.Time) (*SupportSession, error) {
	var out *SupportSession
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var revoked *time.Time
		var clientID int64
		var hostname string
		var winUser *string
		err := tx.QueryRow(ctx, `SELECT revoked_at, client_id, hostname, win_user FROM devices WHERE id=$1 FOR UPDATE`, deviceID).
			Scan(&revoked, &clientID, &hostname, &winUser)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if revoked != nil {
			return ErrDeviceRevoked
		}
		if _, err := tx.Exec(ctx, `UPDATE support_sessions SET state='expired', ended_at=$2, end_reason='agent_never_connected'
			WHERE device_id=$1 AND state='redeemed'`, deviceID, now); err != nil {
			return err
		}
		out, err = scanSession(tx.QueryRow(ctx, `INSERT INTO support_sessions
			(code_expires_at, state, created_by, created_at, client_id, device_id, agent_hostname, agent_username)
			VALUES ($1,'redeemed',$2,$1,$3,$4,$5,$6) RETURNING `+sessionCols, now, operatorID, clientID, deviceID, hostname, winUser))
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO ws_tokens (token_hash, session_id, created_at, expires_at) VALUES ($1,$2,$3,$4)`,
			wsHash, out.ID, now, wsExpires)
		return err
	})
	return out, err
}

// SetDeviceHost anota por qué nombre del servidor se conectó el equipo y devuelve el
// anterior ("" si no había).
func (s *Store) SetDeviceHost(ctx context.Context, id, host string) (string, error) {
	var prev string
	err := s.pool.QueryRow(ctx, `UPDATE devices d SET last_host=$2
		FROM (SELECT id, coalesce(last_host, '') AS last_host FROM devices WHERE id=$1) old
		WHERE d.id = old.id RETURNING old.last_host`, id, host).Scan(&prev)
	return prev, err
}

// SaveInventory guarda el inventario (JSON ya validado) de un equipo.
func (s *Store) SaveInventory(ctx context.Context, id string, inventory []byte, at time.Time) error {
	tag, err := s.pool.Exec(ctx, `UPDATE devices SET inventory=$2, inventory_at=$3 WHERE id=$1`, id, inventory, at)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}
