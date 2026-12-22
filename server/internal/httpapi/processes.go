package httpapi

import (
	"errors"
	"net/http"

	"soporte/server/internal/app"
	"soporte/server/internal/store"
)

// processErr traduce los errores de los procesos de un equipo. Devuelve false si no
// era uno de ellos.
func processErr(w http.ResponseWriter, err error) bool {
	switch {
	case errors.Is(err, store.ErrNotFound):
		writeErr(w, http.StatusNotFound, "no existe")
	case errors.Is(err, app.ErrDeviceRevoked):
		writeErr(w, http.StatusGone, "el equipo fue revocado")
	case errors.Is(err, app.ErrDeviceOffline):
		writeErr(w, http.StatusConflict, "el equipo no está en línea")
	case errors.Is(err, app.ErrAgentTooOld):
		writeErr(w, http.StatusConflict, "actualiza el agente a "+app.ProcessesMinVersion+" o mayor para ver los procesos")
	case errors.Is(err, app.ErrDeviceTimeout), errors.Is(err, app.ErrDeviceBusy):
		writeErr(w, statusRemoteFailed, "el equipo no respondió a tiempo")
	case errors.Is(err, app.ErrDeviceBadReply):
		writeErr(w, statusRemoteFailed, "el equipo respondió algo inválido")
	case errors.Is(err, app.ErrProcessNotFound):
		writeErr(w, http.StatusNotFound, "el proceso ya no existe")
	case errors.Is(err, app.ErrProcessCritical):
		writeErr(w, http.StatusForbidden, "es un proceso crítico de Windows: terminarlo apagaría el equipo")
	case errors.Is(err, app.ErrProcessDenied):
		writeErr(w, http.StatusForbidden, "Windows no dejó terminar el proceso")
	case errors.Is(err, app.ErrProcessKillError):
		writeErr(w, statusRemoteFailed, "no se pudo terminar el proceso")
	default:
		return false
	}
	return true
}

func (s *Server) handleListProcesses(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListProcesses(r.Context(), r.PathValue("id"))
	if err != nil {
		if !processErr(w, err) {
			s.internalError(w, "procesos", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, list)
}

type killReq struct {
	PID     uint32 `json:"pid"`
	Started int64  `json:"started"`
}

func (s *Server) handleKillProcess(w http.ResponseWriter, r *http.Request) {
	var req killReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	err := s.svc.KillProcess(r.Context(), operatorFrom(r), r.PathValue("id"), req.PID, req.Started, s.clientIP(r))
	if err != nil {
		if !processErr(w, err) {
			s.internalError(w, "terminar proceso", err)
		}
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
