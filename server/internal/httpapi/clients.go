package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

type clientReq struct {
	Company string `json:"company"`
	Name    string `json:"name"`
	Notes   string `json:"notes"`
}

// validText: texto UTF-8 sin caracteres de control (salvo saltos de línea en
// notas), con largo entre min y max caracteres.
func validText(s string, min, max int) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) && r != '\n' {
			return false
		}
	}
	return true
}

func (c *clientReq) normalize() string {
	c.Company = strings.TrimSpace(c.Company)
	c.Name = strings.TrimSpace(c.Name)
	c.Notes = strings.TrimSpace(c.Notes)
	switch {
	case !validText(c.Name, 1, 80) || strings.ContainsRune(c.Name, '\n'):
		return "el nombre del cliente es obligatorio (hasta 80 caracteres)"
	case !validText(c.Company, 0, 80) || strings.ContainsRune(c.Company, '\n'):
		return "la empresa admite hasta 80 caracteres"
	case !validText(c.Notes, 0, 1000):
		return "las notas admiten hasta 1000 caracteres"
	}
	return ""
}

func (s *Server) handleListClients(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.Store.ListClients(r.Context())
	if err != nil {
		s.internalError(w, "clientes", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateClient(w http.ResponseWriter, r *http.Request) {
	var req clientReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := req.normalize(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	op := operatorFrom(r)
	c, err := s.svc.Store.CreateClient(r.Context(), req.Company, req.Name, req.Notes, op.ID, s.svc.Clock.Now())
	if errors.Is(err, store.ErrDuplicateClient) {
		writeErr(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		s.internalError(w, "crear cliente", err)
		return
	}
	s.svc.AuditClient(r.Context(), op, "client_created", c.ID, s.clientIP(r))
	writeJSON(w, http.StatusCreated, c)
}

func (s *Server) handleUpdateClient(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no existe")
		return
	}
	var req clientReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := req.normalize(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	c, err := s.svc.Store.UpdateClient(r.Context(), id, req.Company, req.Name, req.Notes)
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, store.ErrDuplicateClient):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internalError(w, "editar cliente", err)
	default:
		s.svc.AuditClient(r.Context(), operatorFrom(r), "client_updated", c.ID, s.clientIP(r))
		writeJSON(w, http.StatusOK, c)
	}
}

// handleDeleteClient elimina una PC (revoca su equipo; el historial queda).
func (s *Server) handleDeleteClient(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeErr(w, http.StatusNotFound, "no existe")
		return
	}
	err = s.svc.DeleteClient(r.Context(), operatorFrom(r), id, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrUnknownClient):
		writeErr(w, http.StatusNotFound, "no existe")
	case err != nil:
		s.internalError(w, "eliminar PC", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
