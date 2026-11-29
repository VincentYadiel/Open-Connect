package app

import (
	"context"
	"errors"

	"soporte/server/internal/store"
)

// liveStates son los estados de una sesión que todavía no terminó.
var liveStates = map[string]bool{
	store.StatePending: true, store.StateRedeemed: true, store.StateAgentConnected: true,
	store.StateConsented: true, store.StateActive: true,
}

// DeleteClient elimina una PC: revoca sus equipos (el programa queda instalado pero
// sin acceso), termina sus sesiones en curso y códigos sin usar, invalida sus
// instaladores y la quita de las listas. Su historial (sesiones, auditoría) queda.
// Lo puede hacer cualquier técnico, igual que revocar.
func (s *Service) DeleteClient(ctx context.Context, op *store.Operator, id int64, ip string) error {
	c, err := s.Store.Client(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrUnknownClient
	}
	if err != nil {
		return err
	}
	devs, err := s.Store.ListDevices(ctx, &id)
	if err != nil {
		return err
	}
	revoked := 0
	for _, d := range devs {
		if d.RevokedAt != nil {
			continue
		}
		if err := s.RevokeDevice(ctx, op, d.ID, ip); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		revoked++
	}
	sessions, err := s.Store.ListSessions(ctx, store.SessionFilter{ClientID: &id, Limit: 500})
	if err != nil {
		return err
	}
	for _, ss := range sessions {
		if liveStates[ss.State] {
			if err := s.EndSession(ctx, op, ss.ID, ip); err != nil && !errors.Is(err, store.ErrNotFound) {
				return err
			}
		}
	}
	if err := s.Store.DeleteClient(ctx, id, op.ID, s.now()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrUnknownClient
		}
		return err
	}
	meta := map[string]any{"client_id": id, "name": c.Name, "devices_revoked": revoked}
	if c.Company != nil {
		meta["company"] = *c.Company
	}
	s.audit(ctx, store.AuditEvent{Type: "client_deleted", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip), Meta: meta})
	return nil
}
