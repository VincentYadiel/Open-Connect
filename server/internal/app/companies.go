package app

import (
	"context"
	"errors"

	"soporte/server/internal/store"
)

// ErrUnknownCompany: la empresa no existe.
var ErrUnknownCompany = errors.New("la empresa no existe")

// Las empresas las maneja cualquier técnico (como las PCs): crear, renombrar, borrar
// las vacías y mover PCs entre ellas. Todo queda en la auditoría.

// CreateCompany crea una empresa vacía.
func (s *Service) CreateCompany(ctx context.Context, op *store.Operator, name, ip string) (*store.Company, error) {
	c, err := s.Store.CreateCompany(ctx, name, op.ID, s.now())
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "company_created", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"company_id": c.ID, "name": c.Name}})
	return c, nil
}

// RenameCompany cambia el nombre de una empresa.
func (s *Service) RenameCompany(ctx context.Context, op *store.Operator, id int64, name, ip string) (*store.Company, error) {
	c, old, err := s.Store.RenameCompany(ctx, id, name)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnknownCompany
	}
	if err != nil {
		return nil, err
	}
	if old != c.Name {
		s.audit(ctx, store.AuditEvent{Type: "company_renamed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
			Meta: map[string]any{"company_id": c.ID, "name": c.Name, "old_name": old}})
	}
	return c, nil
}

// DeleteCompany borra una empresa sin PCs.
func (s *Service) DeleteCompany(ctx context.Context, op *store.Operator, id int64, ip string) error {
	name, err := s.Store.DeleteCompany(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return ErrUnknownCompany
	}
	if err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "company_deleted", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"company_id": id, "name": name}})
	return nil
}

// MoveClients pasa PCs a otra empresa (nil = sin empresa). Una PC está siempre en
// una sola empresa: moverla la saca de la anterior.
func (s *Service) MoveClients(ctx context.Context, op *store.Operator, ids []int64, companyID *int64, ip string) error {
	name, err := s.Store.MoveClients(ctx, ids, companyID)
	if errors.Is(err, store.ErrNotFound) {
		if companyID != nil {
			if _, e := s.Store.Company(ctx, *companyID); errors.Is(e, store.ErrNotFound) {
				return ErrUnknownCompany
			}
		}
		return ErrUnknownClient
	}
	if err != nil {
		return err
	}
	meta := map[string]any{"client_ids": ids, "company": name}
	if companyID != nil {
		meta["company_id"] = *companyID
	}
	s.audit(ctx, store.AuditEvent{Type: "clients_moved", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip), Meta: meta})
	return nil
}
