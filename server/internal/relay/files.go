package relay

// Canal de archivos (ver docs/protocolo.md). El servidor no interpreta los datos:
// valida el esquema de cada mensaje, aplica la compuerta de consentimiento,
// controla la ventana de bytes sin confirmar y audita cada transferencia.

import (
	"context"
	"encoding/binary"

	"encoding/json"
	"errors"
	"github.com/coder/websocket"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Canales de los frames binarios (primer byte).
const (
	ChanVideo byte = 0x01
	ChanFile  byte = 0x02
)

const (
	// FileHeader: canal (1) + id u32 (4) + offset u64 (8).
	FileHeader = 1 + 4 + 8
	// MaxFileChunk es el máximo de datos por frame de archivo.
	MaxFileChunk = 256 << 10
	// FileWindow es el máximo de bytes enviados y sin confirmar por transferencia.
	FileWindow = 4 << 20
	// MaxListBytes es el tamaño máximo de un fs_list_result.
	MaxListBytes = 4 << 20
	// MaxListEntries es la cantidad máxima de entradas de un listado.
	MaxListEntries = 20000
	// MaxTransfers por sesión.
	MaxTransfers = 32
	fileQueue    = 64
)

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ---------- Mensajes ----------

type fsList struct {
	Type string `json:"type"`
	Req  uint32 `json:"req"`
	Path string `json:"path"`
}

type fsDownload struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	Path   string `json:"path"`
	Offset int64  `json:"offset"`
}

type fsUpload struct {
	Type      string `json:"type"`
	ID        uint32 `json:"id"`
	Dir       string `json:"dir"`
	Name      string `json:"name"`
	Size      int64  `json:"size"`
	Overwrite bool   `json:"overwrite"`
}

type fsUploadDone struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	SHA256 string `json:"sha256"`
}

type fsCancel struct {
	Type string `json:"type"`
	ID   uint32 `json:"id"`
}

type fsAck struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	Offset int64  `json:"offset"`
}

type fsEntry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	// Path solo en el listado raíz (unidades y carpetas conocidas): ruta absoluta
	// a la que lleva la entrada. Ahí Name es una etiqueta ("C:", "Escritorio").
	Path string `json:"path,omitempty"`
}

type fsListResult struct {
	Type    string    `json:"type"`
	Req     uint32    `json:"req"`
	Path    string    `json:"path"`
	Entries []fsEntry `json:"entries"`
	Error   string    `json:"error,omitempty"`
}

type fsDownloadStart struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Offset int64  `json:"offset"`
	Zip    bool   `json:"zip"`
}

type fsDownloadDone struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	SHA256 string `json:"sha256"`
}

type fsUploadReady struct {
	Type   string `json:"type"`
	ID     uint32 `json:"id"`
	Offset int64  `json:"offset"`
}

type fsUploadResult struct {
	Type  string `json:"type"`
	ID    uint32 `json:"id"`
	OK    bool   `json:"ok"`
	Path  string `json:"path,omitempty"`
	Error string `json:"error,omitempty"`
}

type fsError struct {
	Type  string `json:"type"`
	ID    uint32 `json:"id"`
	Error string `json:"error"`
	Code  string `json:"code,omitempty"`
}

// ---------- Validación ----------

func validPath(s string, allowEmpty bool) bool {
	if s == "" {
		return allowEmpty
	}
	if !utf8.ValidString(s) || utf8.RuneCountInString(s) > 1024 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// validName: un solo componente de ruta, sin separadores ni caracteres que Windows prohíbe.
func validName(s string) bool {
	if s == "" || s == "." || s == ".." || !utf8.ValidString(s) || utf8.RuneCountInString(s) > 255 {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return false
		}
	}
	return true
}

func validText(s string, max int) bool {
	return utf8.ValidString(s) && utf8.RuneCountInString(s) <= max
}

func peekType(data []byte) string {
	var t struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(data, &t)
	return t.Type
}

// decodeConsoleFS valida un mensaje de archivos de la consola y devuelve la versión
// re-serializable (solo campos validados).
func decodeConsoleFS(typ string, data []byte) (any, error) {
	switch typ {
	case "fs_list":
		var m fsList
		if err := strictUnmarshal(data, &m); err != nil || !validPath(m.Path, true) {
			return nil, errors.New("fs_list inválido")
		}
		return m, nil
	case "fs_download":
		var m fsDownload
		if err := strictUnmarshal(data, &m); err != nil || !validPath(m.Path, false) || m.Offset < 0 {
			return nil, errors.New("fs_download inválido")
		}
		return m, nil
	case "fs_upload":
		var m fsUpload
		if err := strictUnmarshal(data, &m); err != nil || !validPath(m.Dir, false) || !validName(m.Name) || m.Size < 0 {
			return nil, errors.New("fs_upload inválido")
		}
		return m, nil
	case "fs_upload_done":
		var m fsUploadDone
		if err := strictUnmarshal(data, &m); err != nil || !sha256Re.MatchString(m.SHA256) {
			return nil, errors.New("fs_upload_done inválido")
		}
		return m, nil
	case "fs_cancel":
		var m fsCancel
		if err := strictUnmarshal(data, &m); err != nil {
			return nil, errors.New("fs_cancel inválido")
		}
		return m, nil
	case "fs_ack":
		var m fsAck
		if err := strictUnmarshal(data, &m); err != nil || m.Offset < 0 {
			return nil, errors.New("fs_ack inválido")
		}
		return m, nil
	}
	return nil, errors.New("tipo de mensaje desconocido")
}

// decodeAgentFS valida un mensaje de archivos del agente.
func decodeAgentFS(typ string, data []byte) (any, error) {
	switch typ {
	case "fs_list_result":
		var m fsListResult
		if err := strictUnmarshal(data, &m); err != nil || !validPath(m.Path, true) || len(m.Entries) > MaxListEntries || !validText(m.Error, 300) {
			return nil, errors.New("fs_list_result inválido")
		}
		for _, e := range m.Entries {
			var ok bool
			if m.Path == "" {
				ok = e.Dir && validPath(e.Path, false) && e.Name != "" && validPath(e.Name, false) && utf8.RuneCountInString(e.Name) <= 255
			} else {
				ok = e.Path == "" && validName(e.Name)
			}
			if !ok || e.Size < -1 {
				return nil, errors.New("entrada de listado inválida")
			}
		}
		if m.Entries == nil {
			m.Entries = []fsEntry{}
		}
		return m, nil
	case "fs_download_start":
		var m fsDownloadStart
		if err := strictUnmarshal(data, &m); err != nil || !validName(m.Name) || m.Size < -1 || m.Offset < 0 {
			return nil, errors.New("fs_download_start inválido")
		}
		return m, nil
	case "fs_download_done":
		var m fsDownloadDone
		if err := strictUnmarshal(data, &m); err != nil || !sha256Re.MatchString(m.SHA256) {
			return nil, errors.New("fs_download_done inválido")
		}
		return m, nil
	case "fs_upload_ready":
		var m fsUploadReady
		if err := strictUnmarshal(data, &m); err != nil || m.Offset < 0 {
			return nil, errors.New("fs_upload_ready inválido")
		}
		return m, nil
	case "fs_upload_result":
		var m fsUploadResult
		if err := strictUnmarshal(data, &m); err != nil || !validPath(m.Path, true) || !validText(m.Error, 300) {
			return nil, errors.New("fs_upload_result inválido")
		}
		return m, nil
	case "fs_error":
		var m fsError
		if err := strictUnmarshal(data, &m); err != nil || !validText(m.Error, 300) || !validText(m.Code, 32) {
			return nil, errors.New("fs_error inválido")
		}
		return m, nil
	case "fs_ack":
		var m fsAck
		if err := strictUnmarshal(data, &m); err != nil || m.Offset < 0 {
			return nil, errors.New("fs_ack inválido")
		}
		return m, nil
	}
	return nil, errors.New("tipo de mensaje desconocido")
}

// ---------- Transferencias en curso ----------

type transfer struct {
	upload bool   // consola → agente
	path   string // ruta de origen (descarga) o carpeta de destino (subida)
	name   string
	size   int64
	sha256 string
	sent   int64 // mayor offset+len reenviado
	acked  int64 // último offset confirmado por el receptor
}

func (t *transfer) direction() string {
	if t.upload {
		return "upload"
	}
	return "download"
}

func (t *transfer) meta() map[string]any {
	m := map[string]any{"direction": t.direction(), "name": t.name}
	if t.upload {
		m["dir"] = t.path
	} else {
		m["path"] = t.path
	}
	if t.size >= 0 {
		m["size"] = t.size
	}
	return m
}

// parseFileFrame devuelve id y offset de un frame de archivo.
func parseFileFrame(b []byte) (id uint32, offset int64, n int, ok bool) {
	if len(b) < FileHeader || b[0] != ChanFile || len(b)-FileHeader > MaxFileChunk {
		return 0, 0, 0, false
	}
	id = binary.LittleEndian.Uint32(b[1:5])
	off := binary.LittleEndian.Uint64(b[5:13])
	if off > 1<<62 {
		return 0, 0, 0, false
	}
	return id, int64(off), len(b) - FileHeader, true
}

// ---------- Reenvío ----------

// forwardChunk reenvía un bloque de archivo y controla la ventana. fromConsole
// indica el sentido (subida). Los bloques de transferencias desconocidas o
// canceladas se descartan en silencio (pueden estar en vuelo).
func (h *hub) forwardChunk(b []byte, fromConsole bool) error {
	id, off, n, ok := parseFileFrame(b)
	if !ok {
		return errors.New("frame de archivo inválido")
	}
	h.mu.Lock()
	t := h.transfers[id]
	var dst *peer
	if fromConsole {
		dst = h.agent
	} else {
		dst = h.console
	}
	if t == nil || t.upload != fromConsole || dst == nil {
		h.mu.Unlock()
		return nil
	}
	if end := off + int64(n); end > t.sent {
		t.sent = end
	}
	over := t.sent-t.acked > FileWindow+MaxFileChunk
	h.mu.Unlock()
	if over {
		return errors.New("se excedió la ventana de control de flujo")
	}
	if !dst.sendData(websocket.MessageBinary, b) {
		return errors.New("cola de archivos llena")
	}
	return nil
}

func (h *hub) fromConsoleFS(p *peer, msg any) {
	h.mu.Lock()
	agent := h.agent
	var audit []struct {
		typ  string
		meta map[string]any
	}
	add := func(typ string, meta map[string]any) {
		audit = append(audit, struct {
			typ  string
			meta map[string]any
		}{typ, meta})
	}
	reject := ""
	switch m := msg.(type) {
	case fsDownload:
		if _, exists := h.transfers[m.ID]; !exists && len(h.transfers) >= MaxTransfers {
			reject = "demasiadas transferencias simultáneas"
			break
		}
		t := &transfer{path: m.Path, name: lastElem(m.Path), size: -1, sent: m.Offset, acked: m.Offset}
		h.transfers[m.ID] = t
		meta := t.meta()
		if m.Offset > 0 {
			meta["resume_offset"] = m.Offset
		}
		add("file_download", meta)
	case fsUpload:
		if _, exists := h.transfers[m.ID]; !exists && len(h.transfers) >= MaxTransfers {
			reject = "demasiadas transferencias simultáneas"
			break
		}
		t := &transfer{upload: true, path: m.Dir, name: m.Name, size: m.Size}
		h.transfers[m.ID] = t
		add("file_upload", t.meta())
	case fsUploadDone:
		if t := h.transfers[m.ID]; t != nil && t.upload {
			t.sha256 = m.SHA256
		}
	case fsCancel:
		if t := h.transfers[m.ID]; t != nil {
			meta := t.meta()
			meta["error"] = "cancelada por el técnico"
			add("file_transfer_failed", meta)
			delete(h.transfers, m.ID)
		}
	case fsAck:
		if t := h.transfers[m.ID]; t != nil && !t.upload && m.Offset > t.acked {
			t.acked = m.Offset
		}
	}
	h.mu.Unlock()
	for _, a := range audit {
		h.r.ev.FileEvent(context.Background(), h.id, p.opID, p.op, a.typ, a.meta)
	}
	if reject != "" {
		id := idOf(msg)
		h.sendTo(p, fsError{Type: "fs_error", ID: id, Error: reject, Code: "busy"})
		return
	}
	h.sendFile(agent, msg) // re-serializado: solo campos validados
}

func (h *hub) fromAgentFS(msg any) {
	h.mu.Lock()
	console := h.console
	opID, op := h.opID, h.op
	var typ string
	var meta map[string]any
	switch m := msg.(type) {
	case fsDownloadStart:
		if t := h.transfers[m.ID]; t != nil && !t.upload {
			t.size = m.Size
			t.name = m.Name
		}
	case fsDownloadDone:
		if t := h.transfers[m.ID]; t != nil && !t.upload {
			typ, meta = "file_transfer_done", t.meta()
			meta["sha256"] = m.SHA256
			delete(h.transfers, m.ID)
		}
	case fsUploadResult:
		if t := h.transfers[m.ID]; t != nil && t.upload {
			meta = t.meta()
			if m.OK {
				typ = "file_transfer_done"
				meta["path"] = m.Path
				meta["sha256"] = t.sha256
			} else {
				typ = "file_transfer_failed"
				meta["error"] = m.Error
			}
			delete(h.transfers, m.ID)
		}
	case fsError:
		if t := h.transfers[m.ID]; t != nil {
			typ, meta = "file_transfer_failed", t.meta()
			meta["error"] = m.Error
			delete(h.transfers, m.ID)
		}
	case fsAck:
		if t := h.transfers[m.ID]; t != nil && t.upload && m.Offset > t.acked {
			t.acked = m.Offset
		}
	case fsUploadReady:
		if t := h.transfers[m.ID]; t != nil && t.upload {
			t.sent, t.acked = m.Offset, m.Offset
		}
	}
	h.mu.Unlock()
	if typ != "" {
		h.r.ev.FileEvent(context.Background(), h.id, opID, op, typ, meta)
	}
	h.sendFile(console, msg)
}

// dataFrame es un frame de la cola de archivos (bloque binario o mensaje fs_*).
type dataFrame struct {
	typ websocket.MessageType
	b   []byte
}

// sendFile encola un mensaje fs_* detrás de los bloques ya encolados, para no
// alterar el orden. Si la cola está llena, el otro lado no respetó la ventana.
func (h *hub) sendFile(p *peer, v any) {
	if p == nil {
		return
	}
	if !p.sendData(websocket.MessageText, mustJSON(v)) {
		go h.end(ReasonSlowPeer, "system")
	}
}

func idOf(msg any) uint32 {
	switch m := msg.(type) {
	case fsDownload:
		return m.ID
	case fsUpload:
		return m.ID
	}
	return 0
}

// lastElem devuelve el último componente de una ruta de Windows.
func lastElem(p string) string {
	p = strings.TrimRight(p, `\/`)
	if i := strings.LastIndexAny(p, `\/`); i >= 0 {
		return p[i+1:]
	}
	return p
}
