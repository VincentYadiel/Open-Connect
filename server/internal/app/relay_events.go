package app

import (
	"context"
	"errors"
	"time"

	"soporte/server/internal/relay"
	"soporte/server/internal/store"
)

// RelayEvents conecta el relay con la base de datos y la auditoría.
type RelayEvents struct{ S *Service }

var _ relay.Events = RelayEvents{}

// AgentConnected marca la sesión como agent_connected.
func (e RelayEvents) AgentConnected(ctx context.Context, id string) error {
	if err := e.S.Store.Transition(ctx, id, store.StateAgentConnected, e.S.now()); err != nil {
		return err
	}
	e.S.audit(ctx, store.AuditEvent{Type: "agent_connected", Actor: "agent", SessionID: &id})
	return nil
}

// Consented registra el consentimiento del usuario del equipo.
func (e RelayEvents) Consented(ctx context.Context, id string) error {
	if err := e.S.Store.Transition(ctx, id, store.StateConsented, e.S.now()); err != nil {
		return err
	}
	ev := store.AuditEvent{Type: "consent_granted", Actor: "agent", SessionID: &id}
	if ss, err := e.S.Store.Session(ctx, id); err == nil && ss.DeviceID != nil {
		// Acceso desatendido: el consentimiento se dio al instalar.
		ev.Meta = map[string]any{"via": "install", "device_id": *ss.DeviceID}
	}
	e.S.audit(ctx, ev)
	return nil
}

// ConsentDenied registra el rechazo (la sesión termina enseguida).
func (e RelayEvents) ConsentDenied(ctx context.Context, id string) {
	e.S.audit(ctx, store.AuditEvent{Type: "consent_denied", Actor: "agent", SessionID: &id})
}

// Activated marca la sesión como activa (consentimiento + consola presente).
func (e RelayEvents) Activated(ctx context.Context, id string) error {
	if err := e.S.Store.Transition(ctx, id, store.StateActive, e.S.now()); err != nil {
		return err
	}
	e.S.audit(ctx, store.AuditEvent{Type: "session_active", Actor: "system", SessionID: &id})
	return nil
}

// ConsoleAttached audita que el operador abrió el visor.
func (e RelayEvents) ConsoleAttached(ctx context.Context, id string, opID int64, op string) {
	e.S.audit(ctx, store.AuditEvent{Type: "console_connected", Actor: "operator:" + op, OperatorID: &opID, SessionID: &id})
}

// ConsoleDetached audita que el operador cerró el visor.
func (e RelayEvents) ConsoleDetached(ctx context.Context, id string, opID int64, op string) {
	e.S.audit(ctx, store.AuditEvent{Type: "console_disconnected", Actor: "operator:" + op, OperatorID: &opID, SessionID: &id})
}

// Ended persiste el fin y audita la duración.
func (e RelayEvents) Ended(ctx context.Context, id, reason, by string) {
	e.S.endInStore(ctx, id, reason, by, nil, "")
}

func (s *Service) endInStore(ctx context.Context, id, reason, by string, opID *int64, ip string) bool {
	ss, err := s.Store.EndSession(ctx, id, reason, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return false
	}
	if err != nil {
		if s.Log != nil {
			s.Log.Error("terminar sesión", "session_id", id, "err", err)
		}
		return false
	}
	meta := map[string]any{"reason": reason, "by": by}
	if ss.AgentConnectedAt != nil && ss.EndedAt != nil {
		meta["duration_s"] = int(ss.EndedAt.Sub(*ss.AgentConnectedAt) / time.Second)
	}
	if ss.AgentHostname != nil {
		meta["hostname"] = *ss.AgentHostname
	}
	s.audit(ctx, store.AuditEvent{Type: "session_ended", Actor: by, OperatorID: opID, SessionID: &id, IP: optIP(ip), Meta: meta})
	return true
}

// EndSession la termina el operador desde la API: si está viva en el relay, se corta
// ahí (y el relay persiste); si no (por ejemplo, un código sin usar), solo en la base.
func (s *Service) EndSession(ctx context.Context, op *store.Operator, id, ip string) error {
	if s.Relay != nil && s.Relay.End(id, relay.ReasonOperator, "operator:"+op.Username) {
		return nil
	}
	if !s.endInStore(ctx, id, relay.ReasonOperator, "operator:"+op.Username, &op.ID, ip) {
		return store.ErrNotFound
	}
	return nil
}

// FileEvent audita una transferencia de archivos (rutas, nombres, tamaños y hash;
// nunca el contenido).
func (e RelayEvents) FileEvent(ctx context.Context, id string, opID int64, op, typ string, meta map[string]any) {
	ev := store.AuditEvent{Type: typ, Actor: "operator:" + op, SessionID: &id, Meta: meta}
	if opID != 0 {
		ev.OperatorID = &opID
	}
	e.S.audit(ctx, ev)
}
