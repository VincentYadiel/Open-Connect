package httpapi

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
)

const maxJSONBody = 8 << 10

type apiError struct {
	Error string `json:"error"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// statusRemoteFailed es la respuesta cuando falla algo fuera del servidor (un equipo
// que no responde o responde mal, un destino de respaldos inalcanzable). No se usan
// 502/504: Cloudflare y otros proxies cambian esas respuestas por su propia página y
// la consola perdería el motivo.
const statusRemoteFailed = http.StatusUnprocessableEntity

func writeErr(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, apiError{Error: msg})
}

// readJSON exige Content-Type JSON, limita el tamaño y rechaza campos desconocidos.
func readJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	return readJSONLimit(w, r, dst, maxJSONBody)
}

// readJSONLimit es readJSON con otro tamaño máximo.
func readJSONLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) error {
	mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mt != "application/json" {
		return errors.New("se espera Content-Type: application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return errors.New("JSON inválido")
	}
	if dec.More() {
		return errors.New("JSON inválido")
	}
	return nil
}
