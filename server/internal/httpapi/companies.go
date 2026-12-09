package httpapi

import (
	"errors"
	"net/http"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

type companyReq struct {
	Name string `json:"name"`
}

func (c *companyReq) normalize() string {
	c.Name = strings.TrimSpace(c.Name)
	if !validText(c.Name, 1, 80) || strings.ContainsRune(c.Name, '\n') {
		return "el nombre de la empresa es obligatorio (hasta 80 caracteres)"
	}
	return ""
}

func (s *Server) handleListCompanies(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.Store.ListCompanies(r.Context())
	if err != nil {
		s.internalError(w, "empresas", err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleCreateCompany(w http.ResponseWriter, r *http.Request) {
	var req companyReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := req.normalize(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	c, err := s.svc.CreateCompany(r.Context(), operatorFrom(r), req.Name, s.clientIP(r))
	switch {
	case errors.Is(err, store.ErrDuplicateCompany):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internalError(w, "crear empresa", err)
	default:
		writeJSON(w, http.StatusCreated, c)
	}
}

func (s *Server) handleRenameCompany(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	var req companyReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	if msg := req.normalize(); msg != "" {
		writeErr(w, http.StatusBadRequest, msg)
		return
	}
	c, err := s.svc.RenameCompany(r.Context(), operatorFrom(r), id, req.Name, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrUnknownCompany):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, store.ErrDuplicateCompany):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internalError(w, "renombrar empresa", err)
	default:
		writeJSON(w, http.StatusOK, c)
	}
}

func (s *Server) handleDeleteCompany(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	err := s.svc.DeleteCompany(r.Context(), operatorFrom(r), id, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrUnknownCompany):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, store.ErrCompanyNotEmpty):
		writeErr(w, http.StatusConflict, err.Error())
	case err != nil:
		s.internalError(w, "borrar empresa", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

type moveClientsReq struct {
	ClientIDs []int64 `json:"client_ids"`
	CompanyID *int64  `json:"company_id"` // null = sin empresa
}

// handleMoveClients pasa PCs a otra empresa (todas o ninguna).
func (s *Server) handleMoveClients(w http.ResponseWriter, r *http.Request) {
	var req moveClientsReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(req.ClientIDs))
	for _, id := range req.ClientIDs {
		if !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > 500 {
		writeErr(w, http.StatusBadRequest, "elige entre 1 y 500 PCs")
		return
	}
	err := s.svc.MoveClients(r.Context(), operatorFrom(r), ids, req.CompanyID, s.clientIP(r))
	switch {
	case errors.Is(err, app.ErrUnknownCompany):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, app.ErrUnknownClient):
		writeErr(w, http.StatusNotFound, "alguna de las PCs no existe")
	case errors.Is(err, store.ErrDuplicateClient):
		writeErr(w, http.StatusConflict, "en esa empresa ya hay una PC con el mismo nombre: cámbiale el nombre antes de moverla")
	case err != nil:
		s.internalError(w, "mover PCs", err)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
