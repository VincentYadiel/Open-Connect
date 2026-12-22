package httpapi

import (
	"errors"
	"net/http"

	"soporte/server/internal/app"
)

// Avisos por webhook: generales (solo administradores) y el propio de cada usuario.

func (s *Server) webhookError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, app.ErrWebhookNotFound):
		writeErr(w, http.StatusNotFound, err.Error())
	case errors.Is(err, app.ErrNoSender):
		writeErr(w, http.StatusServiceUnavailable, err.Error())
	default:
		s.userError(w, "webhook", err)
	}
}

type webhookReq struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
	URL  string `json:"url"`
	Lang string `json:"lang"` // idioma de los avisos: es (por defecto) o en
}

type webhookLangReq struct {
	Lang string `json:"lang"`
}

func (s *Server) handleListWebhooks(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListWebhooks(r.Context(), operatorFrom(r))
	if err != nil {
		s.webhookError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleAddWebhook(w http.ResponseWriter, r *http.Request) {
	var req webhookReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wh, err := s.svc.AddWebhook(r.Context(), operatorFrom(r), req.Name, req.Kind, req.URL, req.Lang, s.clientIP(r))
	if err != nil {
		s.webhookError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, wh)
}

func (s *Server) handleDeleteWebhook(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.svc.DeleteWebhook(r.Context(), operatorFrom(r), id, s.clientIP(r)); err != nil {
		s.webhookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestWebhook(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(w, r)
	if !ok {
		return
	}
	if err := s.svc.TestWebhook(r.Context(), operatorFrom(r), id, false); err != nil {
		s.webhookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleWebhookLang cambia el idioma de un webhook general (mine false) o del propio.
func (s *Server) handleWebhookLang(mine bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var id int64
		if !mine {
			var ok bool
			if id, ok = pathID(w, r); !ok {
				return
			}
		}
		var req webhookLangReq
		if err := readJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		wh, err := s.svc.SetWebhookLang(r.Context(), operatorFrom(r), id, mine, req.Lang, s.clientIP(r))
		if err != nil {
			s.webhookError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, wh)
	}
}

func (s *Server) handleGetMyWebhook(w http.ResponseWriter, r *http.Request) {
	wh, err := s.svc.MyWebhook(r.Context(), operatorFrom(r))
	if err != nil {
		s.internalError(w, "webhook propio", err)
		return
	}
	writeJSON(w, http.StatusOK, wh) // null si no tiene
}

func (s *Server) handleSetMyWebhook(w http.ResponseWriter, r *http.Request) {
	var req webhookReq
	if err := readJSON(w, r, &req); err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	wh, err := s.svc.SetMyWebhook(r.Context(), operatorFrom(r), req.Kind, req.URL, req.Lang, s.clientIP(r))
	if err != nil {
		s.webhookError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, wh)
}

func (s *Server) handleDeleteMyWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.DeleteMyWebhook(r.Context(), operatorFrom(r), s.clientIP(r)); err != nil {
		s.webhookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleTestMyWebhook(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.TestWebhook(r.Context(), operatorFrom(r), 0, true); err != nil {
		s.webhookError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
