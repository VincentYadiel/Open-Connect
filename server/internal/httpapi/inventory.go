package httpapi

import (
	"errors"
	"net/http"

	"soporte/server/internal/app"
)

// inventoryErr traduce los errores del inventario y los servicios.
func inventoryErr(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, app.ErrAgentTooOld):
		writeErr(w, http.StatusConflict, "actualiza el agente a "+app.InventoryMinVersion+" o mayor para ver el inventario y los servicios")
	case errors.Is(err, app.ErrBadServiceAction):
		writeErr(w, http.StatusBadRequest, "acción inválida (start, stop o restart)")
	case errors.Is(err, app.ErrServiceNotFound):
		writeErr(w, http.StatusNotFound, "el servicio no existe")
	case errors.Is(err, app.ErrServiceProtected):
		writeErr(w, http.StatusForbidden, "es el servicio de Open Connect: detenerlo cortaría la conexión")
	case errors.Is(err, app.ErrServiceDenied):
		writeErr(w, http.StatusForbidden, "Windows no dejó hacerlo con ese servicio")
	case errors.Is(err, app.ErrServiceDependents):
		writeErr(w, http.StatusConflict, "otros servicios en marcha dependen de este: detén esos primero")
	case errors.Is(err, app.ErrServiceDisabled):
		writeErr(w, http.StatusConflict, "el servicio está deshabilitado: no se puede iniciar")
	case errors.Is(err, app.ErrServiceTimeout):
		writeErr(w, statusRemoteFailed, "el servicio no respondió a tiempo")
	case errors.Is(err, app.ErrServiceFailed):
		writeErr(w, statusRemoteFailed, "no se pudo")
	default:
		return processErr(w, err)
	}
	return true
}

func (s *Server) handleRefreshInventory(w http.ResponseWriter, r *http.Request) {
	dev, err := s.svc.RefreshInventory(r.Context(), r.PathValue("id"))
	if err != nil {
		if !inventoryErr(w, err) {
			s.internalError(w, "inventario", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, dev)
}

func (s *Server) handleListServices(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListServices(r.Context(), r.PathValue("id"))
	if err != nil {
		if !inventoryErr(w, err) {
			s.internalError(w, "servicios", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type serviceActionReq struct {
	Name   string `json:"name"`
	Action string `json:"action"`
}

func (s *Server) handleServiceAction(w http.ResponseWriter, r *http.Request) {
	var req serviceActionReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	state, err := s.svc.ServiceAction(r.Context(), operatorFrom(r), r.PathValue("id"), req.Name, req.Action, s.clientIP(r))
	if err != nil {
		if !inventoryErr(w, err) {
			s.internalError(w, "servicio", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"state": state})
}
