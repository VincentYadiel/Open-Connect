package httpapi

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"soporte/server/internal/app"
	"soporte/server/internal/backup"
	"soporte/server/internal/store"
)

// maxBackupUpload: tope de un respaldo subido desde la consola para restaurarlo.
const maxBackupUpload = 1 << 30

func backupErr(w http.ResponseWriter, err error) bool {
	var hk *backup.ErrHostKey
	switch {
	case errors.As(err, &hk):
		// SFTP: la consola muestra la huella para que el administrador la confirme.
		writeJSON(w, http.StatusConflict, map[string]string{"error": "confirma la clave del servidor SFTP", "fingerprint": hk.Fingerprint})
	case errors.Is(err, app.ErrBackupNotConfigured):
		writeErr(w, http.StatusConflict, "los respaldos no están configurados")
	case errors.Is(err, app.ErrBackupRunning):
		writeErr(w, http.StatusConflict, "ya se está haciendo un respaldo o una restauración")
	case errors.Is(err, app.ErrBackupBadConfig):
		writeErr(w, http.StatusBadRequest, err.Error())
	case errors.Is(err, app.ErrBackupOtherServer):
		writeErr(w, http.StatusConflict, "este respaldo es de otro servidor (otras claves): restáuralo con el comando del servidor (ver la documentación)")
	case errors.Is(err, backup.ErrBadPassword):
		writeErr(w, http.StatusBadRequest, "contraseña incorrecta o respaldo dañado")
	case errors.Is(err, backup.ErrNotBackup):
		writeErr(w, http.StatusBadRequest, "el archivo no es un respaldo de Open Connect")
	case errors.Is(err, backup.ErrNewer):
		writeErr(w, http.StatusConflict, err.Error())
	case errors.Is(err, store.ErrNotFound), errors.Is(err, os.ErrNotExist):
		writeErr(w, http.StatusNotFound, "no existe")
	default:
		return false
	}
	return true
}

func (s *Server) handleGetBackupSettings(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.GetBackupSettings(r.Context())
	if err != nil {
		s.internalError(w, "respaldos", err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleSaveBackupSettings(w http.ResponseWriter, r *http.Request) {
	var in app.BackupUpdate
	if err := readJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	if err := s.svc.SaveBackupSettings(r.Context(), operatorFrom(r), in, s.clientIP(r)); err != nil {
		if !backupErr(w, err) {
			s.internalError(w, "guardar respaldos", err)
		}
		return
	}
	s.handleGetBackupSettings(w, r)
}

// handleTestBackup: conectarse al destino (con lo que está en el formulario) es un
// error esperable (servidor apagado, contraseña mal): se devuelve como 422 con el motivo.
func (s *Server) handleTestBackup(w http.ResponseWriter, r *http.Request) {
	var in app.BackupUpdate
	if err := readJSON(w, r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, "pedido inválido")
		return
	}
	n, err := s.svc.TestBackupDest(r.Context(), in)
	if err != nil {
		if !backupErr(w, err) {
			writeErr(w, statusRemoteFailed, "no se pudo conectar: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]int{"count": n})
}

func (s *Server) handleRunBackup(w http.ResponseWriter, r *http.Request) {
	st, err := s.svc.RunBackup(r.Context(), operatorFrom(r), s.clientIP(r))
	if err != nil {
		if !backupErr(w, err) {
			writeErr(w, statusRemoteFailed, err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, st)
}

func (s *Server) handleListBackups(w http.ResponseWriter, r *http.Request) {
	list, err := s.svc.ListBackups(r.Context())
	if err != nil {
		if !backupErr(w, err) {
			writeErr(w, statusRemoteFailed, "no se pudo leer el destino: "+err.Error())
		}
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) handleDownloadBackup(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	data, err := s.svc.GetBackup(r.Context(), name)
	if err != nil {
		if !backupErr(w, err) {
			writeErr(w, statusRemoteFailed, "no se pudo leer el destino: "+err.Error())
		}
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/octet-stream")
	h.Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, name))
	h.Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

type restoreReq struct {
	Name     string `json:"name"`
	Password string `json:"password"`
}

// handleRestoreBackup restaura uno del destino (JSON {name, password}) o uno subido
// (multipart: file y password). Responde y después el servidor se reinicia.
func (s *Server) handleRestoreBackup(w http.ResponseWriter, r *http.Request) {
	var data []byte
	var password string
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var req restoreReq
		if err := readJSON(w, r, &req); err != nil {
			writeErr(w, http.StatusBadRequest, "pedido inválido")
			return
		}
		b, err := s.svc.GetBackup(r.Context(), req.Name)
		if err != nil {
			if !backupErr(w, err) {
				writeErr(w, statusRemoteFailed, "no se pudo leer el destino: "+err.Error())
			}
			return
		}
		data, password = b, req.Password
	} else {
		r.Body = http.MaxBytesReader(w, r.Body, maxBackupUpload+1<<20)
		if err := r.ParseMultipartForm(32 << 20); err != nil {
			writeErr(w, http.StatusBadRequest, "no se pudo leer el archivo (¿más de 1 GB?)")
			return
		}
		defer r.MultipartForm.RemoveAll() //nolint:errcheck
		f, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, http.StatusBadRequest, "falta el archivo")
			return
		}
		defer f.Close()
		if data, err = io.ReadAll(io.LimitReader(f, maxBackupUpload)); err != nil {
			writeErr(w, http.StatusBadRequest, "no se pudo leer el archivo")
			return
		}
		password = r.FormValue("password")
	}
	if err := s.svc.RestoreBackup(r.Context(), operatorFrom(r), data, password, s.clientIP(r)); err != nil {
		if !backupErr(w, err) {
			s.internalError(w, "restaurar", err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"restarting": true})
	if f, ok := w.(http.Flusher); ok {
		f.Flush()
	}
	if s.svc.AfterRestore != nil {
		s.svc.AfterRestore()
	}
}
