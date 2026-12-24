// Package store es la capa de acceso a Postgres.
//
// Todas las funciones que dependen de la hora reciben `now` explícito (del reloj
// inyectado), así las pruebas pueden usar un reloj falso también contra la base real.
// Los secretos llegan ya convertidos en hash: este paquete nunca ve un código,
// ticket o token en claro.
package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errores de dominio.
var (
	ErrNotFound       = errors.New("no encontrado")
	ErrTooManyActive  = errors.New("demasiados códigos activos")
	ErrCodeCollision  = errors.New("colisión de código activo")
	ErrBadTransition  = errors.New("transición de estado inválida")
	ErrDuplicateLogin = errors.New("el usuario ya existe")
)

// Estados de una sesión de soporte.
const (
	StatePending        = "pending"
	StateRedeemed       = "redeemed"
	StateAgentConnected = "agent_connected"
	StateConsented      = "consented"
	StateActive         = "active"
	StateEnded          = "ended"
	StateExpired        = "expired"
)

// Store envuelve el pool de conexiones.
type Store struct{ pool *pgxpool.Pool }

// New crea un Store.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Pool expone el pool (para healthchecks).
func (s *Store) Pool() *pgxpool.Pool { return s.pool }

// ---------- Operadores ----------

// Operator es un operador de la consola.
type Operator struct {
	ID            int64
	Username      string
	PasswordHash  string
	TOTPSecretEnc []byte
	TOTPLastStep  int64
	Disabled      bool
	DisplayName   string // vacío = se usa Username
	Role          string // RoleAdmin o RoleTechnician
	// TempPasswordUntil no es nil mientras la contraseña sea la temporal que dio un
	// administrador: hasta cambiarla y registrar el segundo factor, la cuenta solo
	// puede completar su configuración.
	TempPasswordUntil *time.Time
	Passkeys          int // cantidad de passkeys registradas
}

// HasTOTP indica si el operador tiene un secreto TOTP registrado.
func (o *Operator) HasTOTP() bool { return len(o.TOTPSecretEnc) > 0 }

// SetupRequired indica si la cuenta debe completar su configuración (contraseña
// propia y segundo factor: TOTP o passkey) antes de usar la consola.
func (o *Operator) SetupRequired() bool {
	return o.TempPasswordUntil != nil || (!o.HasTOTP() && o.Passkeys == 0)
}

// Roles de la consola.
const (
	RoleAdmin      = "admin"      // usuarios, marca y configuración, además del soporte
	RoleTechnician = "technician" // solo el trabajo de soporte
)

// ValidRole indica si el rol existe.
func ValidRole(r string) bool { return r == RoleAdmin || r == RoleTechnician }

// IsAdmin indica si el operador es administrador.
func (o *Operator) IsAdmin() bool { return o.Role == RoleAdmin }

// Name devuelve el nombre para mostrar del operador.
func (o *Operator) Name() string {
	if o.DisplayName != "" {
		return o.DisplayName
	}
	return o.Username
}

// CreateOperator crea un operador.
func (s *Store) CreateOperator(ctx context.Context, username, passwordHash string, totpEnc []byte, role string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx,
		`INSERT INTO operators (username, password_hash, totp_secret_enc, role) VALUES ($1,$2,$3,$4) RETURNING id`,
		username, passwordHash, totpEnc, role).Scan(&id)
	if isUniqueViolation(err) {
		return 0, ErrDuplicateLogin
	}
	return id, err
}

// operatorCols lista las columnas que lee scanOperator, con el alias de tabla "o".
const operatorCols = `o.id, o.username, o.password_hash, o.totp_secret_enc, o.totp_last_step, o.disabled_at IS NOT NULL,
	coalesce(o.display_name, ''), o.role, o.password_temp_until,
	(SELECT count(*) FROM operator_passkeys p WHERE p.operator_id = o.id)`

func scanOperator(row pgx.Row) (*Operator, error) {
	var o Operator
	err := row.Scan(&o.ID, &o.Username, &o.PasswordHash, &o.TOTPSecretEnc, &o.TOTPLastStep, &o.Disabled, &o.DisplayName, &o.Role,
		&o.TempPasswordUntil, &o.Passkeys)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &o, err
}

// OperatorByUsername busca un operador por nombre.
// CountOperators cuenta los operadores (0 = falta el asistente de primer arranque).
func (s *Store) CountOperators(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM operators`).Scan(&n)
	return n, err
}

func (s *Store) OperatorByUsername(ctx context.Context, username string) (*Operator, error) {
	return scanOperator(s.pool.QueryRow(ctx, `SELECT `+operatorCols+` FROM operators o WHERE o.username=$1`, username))
}

// AdvanceTOTPStep registra el paso TOTP usado si es posterior al último (anti-replay).
// Devuelve false si el paso ya se usó (o uno posterior).
func (s *Store) AdvanceTOTPStep(ctx context.Context, operatorID, step int64) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE operators SET totp_last_step=$2 WHERE id=$1 AND totp_last_step < $2`, operatorID, step)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// SetOperatorDisplayName cambia el nombre para mostrar (vacío = usar el usuario).
func (s *Store) SetOperatorDisplayName(ctx context.Context, username, name string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE operators SET display_name=nullif($2, '') WHERE username=$1`, username, name)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// SetOperatorRole cambia el rol de un operador.
func (s *Store) SetOperatorRole(ctx context.Context, username, role string) error {
	tag, err := s.pool.Exec(ctx, `UPDATE operators SET role=$2 WHERE username=$1`, username, role)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// SetOperatorTOTP reemplaza el secreto TOTP y reinicia el anti-replay.
func (s *Store) SetOperatorTOTP(ctx context.Context, username string, totpEnc []byte) error {
	tag, err := s.pool.Exec(ctx, `UPDATE operators SET totp_secret_enc=$2, totp_last_step=0 WHERE username=$1`, username, totpEnc)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

// CreateOperatorSession guarda una sesión de consola (token como hash).
func (s *Store) CreateOperatorSession(ctx context.Context, tokenHash []byte, operatorID int64, now, expires time.Time, ip, userAgent string) error {
	if len(userAgent) > 256 {
		userAgent = userAgent[:256]
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO operator_sessions (token_hash, operator_id, created_at, last_activity_at, expires_at, ip, user_agent)
		 VALUES ($1,$2,$3,$3,$4,$5,$6)`, tokenHash, operatorID, now, expires, nullStr(ip), nullStr(userAgent))
	return err
}

// OperatorBySession devuelve el operador de una sesión vigente: sin revocar, sin
// vencer y con actividad desde activeSince (cero = sin cierre por inactividad).
func (s *Store) OperatorBySession(ctx context.Context, tokenHash []byte, now, activeSince time.Time) (*Operator, error) {
	o, err := scanOperator(s.pool.QueryRow(ctx, `SELECT `+operatorCols+`
		FROM operator_sessions s JOIN operators o ON o.id = s.operator_id
		WHERE s.token_hash=$1 AND s.revoked_at IS NULL AND s.expires_at > $2 AND s.last_activity_at > $3`,
		tokenHash, now, activeSince))
	if err != nil {
		return nil, err
	}
	if o.Disabled {
		return nil, ErrNotFound
	}
	return o, nil
}

// RevokeOperatorSession cierra una sesión de consola.
func (s *Store) RevokeOperatorSession(ctx context.Context, tokenHash []byte, now time.Time) error {
	_, err := s.pool.Exec(ctx, `UPDATE operator_sessions SET revoked_at=$2 WHERE token_hash=$1 AND revoked_at IS NULL`, tokenHash, now)
	return err
}

// ---------- Sesiones de soporte ----------

// SupportSession es una sesión de soporte.
type SupportSession struct {
	ID               string     `json:"id"`
	State            string     `json:"state"`
	CreatedBy        int64      `json:"-"`
	CreatedAt        time.Time  `json:"created_at"`
	CodeExpiresAt    time.Time  `json:"code_expires_at"`
	CodeUsedAt       *time.Time `json:"code_used_at,omitempty"`
	AgentConnectedAt *time.Time `json:"agent_connected_at,omitempty"`
	ConsentedAt      *time.Time `json:"consented_at,omitempty"`
	ActiveAt         *time.Time `json:"active_at,omitempty"`
	EndedAt          *time.Time `json:"ended_at,omitempty"`
	EndReason        *string    `json:"end_reason,omitempty"`
	AgentHostname    *string    `json:"agent_hostname,omitempty"`
	AgentUsername    *string    `json:"agent_username,omitempty"`
	ClientID         *int64     `json:"client_id,omitempty"`
	ClientName       *string    `json:"client_name,omitempty"`
	ClientCompany    *string    `json:"client_company,omitempty"`
	Note             *string    `json:"note,omitempty"`
	DeviceID         *string    `json:"device_id,omitempty"`      // sesión de un equipo inscrito (sin código)
	ClientDeleted    bool       `json:"client_deleted,omitempty"` // la PC se eliminó (queda el historial)
	OperatorName     string     `json:"operator_name"`
	Platform         string     `json:"platform"` // windows | android
}

const sessionCols = `id::text, state, created_by, created_at, code_expires_at, code_used_at, agent_connected_at,
	consented_at, active_at, ended_at, end_reason, agent_hostname, agent_username, client_id, note, device_id::text,
	(SELECT c.name FROM clients c WHERE c.id = support_sessions.client_id),
	coalesce((SELECT c.company FROM clients c WHERE c.id = support_sessions.client_id), support_sessions.company),
	(SELECT coalesce(o.display_name, o.username) FROM operators o WHERE o.id = support_sessions.created_by),
	coalesce((SELECT c.deleted_at IS NOT NULL FROM clients c WHERE c.id = support_sessions.client_id), false), platform`

func scanSession(row pgx.Row) (*SupportSession, error) {
	var s SupportSession
	err := row.Scan(&s.ID, &s.State, &s.CreatedBy, &s.CreatedAt, &s.CodeExpiresAt, &s.CodeUsedAt, &s.AgentConnectedAt,
		&s.ConsentedAt, &s.ActiveAt, &s.EndedAt, &s.EndReason, &s.AgentHostname, &s.AgentUsername, &s.ClientID, &s.Note, &s.DeviceID,
		&s.ClientName, &s.ClientCompany, &s.OperatorName, &s.ClientDeleted, &s.Platform)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &s, err
}

// CreateSupportSession crea una sesión con su código (como HMAC). Antes marca como
// vencidos los códigos pendientes caducados y respeta el tope de códigos activos.
func (s *Store) CreateSupportSession(ctx context.Context, codeHMAC []byte, operatorID int64, clientID *int64, note string, now, expires time.Time, maxActive int) (*SupportSession, error) {
	return s.CreateCompanySession(ctx, codeHMAC, operatorID, clientID, "", note, now, expires, maxActive)
}

// CreateCompanySession es CreateSupportSession con la empresa (nombre exacto de una
// que existe; "" = ninguna) para una sesión sin PC: la PC que se instale con el
// código queda en ella. Con PC, manda la empresa de la PC.
func (s *Store) CreateCompanySession(ctx context.Context, codeHMAC []byte, operatorID int64, clientID *int64, company, note string, now, expires time.Time, maxActive int) (*SupportSession, error) {
	var out *SupportSession
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Serializa la creación para que el tope de activos sea exacto.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(4242001)`); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE support_sessions SET state='expired', ended_at=$1, end_reason='code_expired'
			WHERE state='pending' AND code_expires_at <= $1`, now); err != nil {
			return err
		}
		var active int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM support_sessions WHERE state='pending'`).Scan(&active); err != nil {
			return err
		}
		if active >= maxActive {
			return ErrTooManyActive
		}
		var err error
		if clientID != nil {
			company = ""
		}
		out, err = scanSession(tx.QueryRow(ctx, `INSERT INTO support_sessions (code_hmac, code_expires_at, created_by, created_at, client_id, note, company)
			VALUES ($1,$2,$3,$4,$5,nullif($6, ''),nullif($7, '')) RETURNING `+sessionCols, codeHMAC, expires, operatorID, now, clientID, note, company))
		if isUniqueViolation(err) {
			return ErrCodeCollision
		}
		return err
	})
	return out, err
}

// RedeemCode canjea un código de forma atómica (un solo éxito aunque haya
// peticiones concurrentes) y crea el ticket del agente.
func (s *Store) RedeemCode(ctx context.Context, codeHMAC []byte, now time.Time, ticketHash []byte, ticketExpires time.Time) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE support_sessions SET code_used_at=$2, state='redeemed'
			WHERE code_hmac=$1 AND state='pending' AND code_used_at IS NULL AND code_expires_at > $2
			RETURNING id::text`, codeHMAC, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO agent_tickets (token_hash, session_id, created_at, expires_at) VALUES ($1,$2,$3,$4)`,
			ticketHash, id, now, ticketExpires)
		return err
	})
	return id, err
}

// ConsumeTicket usa el ticket del agente (un solo uso), guarda hostname y usuario del
// equipo y emite un token WS (como hash).
func (s *Store) ConsumeTicket(ctx context.Context, ticketHash []byte, now time.Time, hostname, username string, wsHash []byte, wsExpires time.Time) (string, error) {
	return s.ConsumePlatformTicket(ctx, ticketHash, now, hostname, username, "windows", wsHash, wsExpires)
}

// ConsumePlatformTicket es ConsumeTicket anotando la plataforma del agente (windows o
// android).
func (s *Store) ConsumePlatformTicket(ctx context.Context, ticketHash []byte, now time.Time, hostname, username, platform string, wsHash []byte, wsExpires time.Time) (string, error) {
	var id string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx, `UPDATE agent_tickets SET used_at=$2
			WHERE token_hash=$1 AND used_at IS NULL AND expires_at > $2 RETURNING session_id::text`, ticketHash, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE support_sessions SET agent_hostname=$2, agent_username=$3, platform=$4
			WHERE id=$1 AND state='redeemed'`, id, hostname, username, platform)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrNotFound
		}
		_, err = tx.Exec(ctx, `INSERT INTO ws_tokens (token_hash, session_id, created_at, expires_at) VALUES ($1,$2,$3,$4)`,
			wsHash, id, now, wsExpires)
		return err
	})
	return id, err
}

// ConsumeWSToken usa un token WS (un solo uso) y devuelve la sesión.
func (s *Store) ConsumeWSToken(ctx context.Context, wsHash []byte, now time.Time) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `UPDATE ws_tokens t SET used_at=$2
		FROM support_sessions s
		WHERE t.token_hash=$1 AND t.used_at IS NULL AND t.expires_at > $2
		  AND s.id = t.session_id AND s.state='redeemed'
		RETURNING t.session_id::text`, wsHash, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	return id, err
}

// transitions define desde qué estados se llega a cada estado y qué columna de
// tiempo se marca.
var transitions = map[string]struct {
	from []string
	col  string
}{
	StateAgentConnected: {[]string{StateRedeemed}, "agent_connected_at"},
	StateConsented:      {[]string{StateAgentConnected}, "consented_at"},
	StateActive:         {[]string{StateConsented}, "active_at"},
}

// Transition cambia el estado de una sesión si el estado actual lo permite.
func (s *Store) Transition(ctx context.Context, id, to string, now time.Time) error {
	t, ok := transitions[to]
	if !ok {
		return fmt.Errorf("%w: %s", ErrBadTransition, to)
	}
	tag, err := s.pool.Exec(ctx, `UPDATE support_sessions SET state=$2, `+t.col+`=$3 WHERE id=$1 AND state = ANY($4)`,
		id, to, now, t.from)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return ErrBadTransition
	}
	return nil
}

// EndSession termina una sesión que no haya terminado. Devuelve la sesión
// actualizada (para calcular la duración en la auditoría).
func (s *Store) EndSession(ctx context.Context, id, reason string, now time.Time) (*SupportSession, error) {
	return scanSession(s.pool.QueryRow(ctx, `UPDATE support_sessions SET state='ended', ended_at=$2, end_reason=$3
		WHERE id=$1 AND state NOT IN ('ended','expired') RETURNING `+sessionCols, id, now, reason))
}

// Session devuelve una sesión por id.
func (s *Store) Session(ctx context.Context, id string) (*SupportSession, error) {
	if !looksLikeUUID(id) {
		return nil, ErrNotFound
	}
	return scanSession(s.pool.QueryRow(ctx, `SELECT `+sessionCols+` FROM support_sessions WHERE id=$1`, id))
}

// SessionFilter filtra la lista de sesiones.
type SessionFilter struct {
	ClientID *int64 // solo las de ese cliente
	NoClient bool   // solo las que no tienen cliente
	Limit    int
}

// ListSessions devuelve las sesiones más recientes, con filtros opcionales.
func (s *Store) ListSessions(ctx context.Context, f SessionFilter) ([]*SupportSession, error) {
	if f.Limit <= 0 || f.Limit > 500 {
		f.Limit = 100
	}
	where, args := "", []any{f.Limit}
	switch {
	case f.ClientID != nil:
		where, args = " WHERE client_id = $2", append(args, *f.ClientID)
	case f.NoClient:
		where = " WHERE client_id IS NULL"
	}
	rows, err := s.pool.Query(ctx, `SELECT `+sessionCols+` FROM support_sessions`+where+` ORDER BY created_at DESC LIMIT $1`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*SupportSession
	for rows.Next() {
		ss, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, ss)
	}
	return out, rows.Err()
}

// ExpireStale marca como vencidas las sesiones cuyo código o ticket caducó sin usarse.
func (s *Store) ExpireStale(ctx context.Context, now time.Time) (int64, error) {
	var total int64
	tag, err := s.pool.Exec(ctx, `UPDATE support_sessions SET state='expired', ended_at=$1, end_reason='code_expired'
		WHERE state='pending' AND code_expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	total += tag.RowsAffected()
	// Canjeadas cuyo agente nunca se conectó: ya no queda ticket ni token WS vigente sin usar.
	tag, err = s.pool.Exec(ctx, `UPDATE support_sessions s SET state='expired', ended_at=$1, end_reason='agent_never_connected'
		WHERE s.state='redeemed'
		  AND NOT EXISTS (SELECT 1 FROM agent_tickets t WHERE t.session_id=s.id AND t.used_at IS NULL AND t.expires_at > $1)
		  AND NOT EXISTS (SELECT 1 FROM ws_tokens w WHERE w.session_id=s.id AND w.used_at IS NULL AND w.expires_at > $1)`, now)
	if err != nil {
		return total, err
	}
	return total + tag.RowsAffected(), nil
}

// EndOrphaned termina las sesiones que estaban conectadas cuando el servidor se
// detuvo (el relay vive en memoria).
func (s *Store) EndOrphaned(ctx context.Context, now time.Time) ([]string, error) {
	rows, err := s.pool.Query(ctx, `UPDATE support_sessions SET state='ended', ended_at=$1, end_reason='server_restart'
		WHERE state IN ('agent_connected','consented','active') RETURNING id::text`, now)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// Purge borra datos vencidos: auditoría más vieja que la retención, sesiones de
// consola caducadas, y tickets/tokens usados o vencidos hace más de un día.
func (s *Store) Purge(ctx context.Context, now time.Time, auditRetention time.Duration) (int64, error) {
	var total int64
	stmts := []struct {
		q   string
		arg time.Time
	}{
		{`DELETE FROM audit_events WHERE at < $1`, now.Add(-auditRetention)},
		{`DELETE FROM operator_sessions WHERE expires_at < $1 OR revoked_at < $1`, now.Add(-24 * time.Hour)},
		{`DELETE FROM operator_login_origins WHERE last_seen < $1`, now.Add(-365 * 24 * time.Hour)},
		{`DELETE FROM agent_tickets WHERE expires_at < $1`, now.Add(-24 * time.Hour)},
		{`DELETE FROM ws_tokens WHERE expires_at < $1`, now.Add(-24 * time.Hour)},
		{`DELETE FROM enrollment_tokens WHERE expires_at < $1`, now.Add(-24 * time.Hour)},
		{`DELETE FROM company_installers WHERE expires_at < $1`, now.Add(-30 * 24 * time.Hour)},
	}
	for _, st := range stmts {
		tag, err := s.pool.Exec(ctx, st.q, st.arg)
		if err != nil {
			return total, err
		}
		total += tag.RowsAffected()
	}
	return total, nil
}

// ---------- Auditoría ----------

// AuditEvent es un evento de auditoría (solo metadatos, sin secretos).
type AuditEvent struct {
	ID         int64          `json:"id"`
	At         time.Time      `json:"at"`
	Type       string         `json:"type"`
	Actor      string         `json:"actor"`
	OperatorID *int64         `json:"operator_id,omitempty"`
	SessionID  *string        `json:"session_id,omitempty"`
	IP         *string        `json:"ip,omitempty"`
	Meta       map[string]any `json:"meta"`
}

// InsertAudit guarda un evento.
func (s *Store) InsertAudit(ctx context.Context, e AuditEvent) error {
	if e.Meta == nil {
		e.Meta = map[string]any{}
	}
	meta, err := json.Marshal(e.Meta)
	if err != nil {
		return err
	}
	var sid any
	if e.SessionID != nil && looksLikeUUID(*e.SessionID) {
		sid = *e.SessionID
	}
	_, err = s.pool.Exec(ctx, `INSERT INTO audit_events (at, type, actor, operator_id, session_id, ip, meta)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, e.At, e.Type, e.Actor, e.OperatorID, sid, e.IP, meta)
	return err
}

// ListAudit devuelve los eventos más recientes, opcionalmente de una sesión.
func (s *Store) ListAudit(ctx context.Context, sessionID string, limit int) ([]AuditEvent, error) {
	q := `SELECT id, at, type, actor, operator_id, session_id::text, ip, meta FROM audit_events`
	args := []any{limit}
	if sessionID != "" {
		if !looksLikeUUID(sessionID) {
			return nil, nil
		}
		q += ` WHERE session_id=$2`
		args = append(args, sessionID)
	}
	q += ` ORDER BY at DESC, id DESC LIMIT $1`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []AuditEvent
	for rows.Next() {
		var e AuditEvent
		var meta []byte
		if err := rows.Scan(&e.ID, &e.At, &e.Type, &e.Actor, &e.OperatorID, &e.SessionID, &e.IP, &meta); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(meta, &e.Meta); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// ---------- utilidades ----------

func isUniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

func nullStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}
