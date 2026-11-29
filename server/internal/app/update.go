package app

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
	"soporte/server/internal/update"
)

// Errores de la actualización del agente.
var (
	ErrNoUpdate       = errors.New("no hay una versión publicada del agente")
	ErrUpToDate       = errors.New("el equipo ya tiene esa versión")
	ErrInvalidDLToken = errors.New("descarga no autorizada")
	ErrUpdatePending  = errors.New("el equipo ya se está actualizando")
)

// pendingTTL: tiempo máximo que una actualización se considera en curso (descarga,
// reemplazo y reinicio del servicio). Termina antes si el equipo reporta la versión.
const pendingTTL = 3 * time.Minute

// pending son las actualizaciones en curso por equipo (en memoria).
var pending = struct {
	mu sync.Mutex
	m  map[string]pendingUpdate
}{m: map[string]pendingUpdate{}}

type pendingUpdate struct {
	to    string
	until time.Time
}

// updateDone olvida la actualización en curso si el equipo ya reporta esa versión.
func updateDone(deviceID, version string) {
	pending.mu.Lock()
	defer pending.mu.Unlock()
	if p, ok := pending.m[deviceID]; ok && p.to == version {
		delete(pending.m, deviceID)
	}
}

// UpdateFailed: el equipo avisa que no instaló la actualización; se libera el botón.
func (b PresenceBackend) UpdateFailed(ctx context.Context, id, reason string) {
	pending.mu.Lock()
	delete(pending.m, id)
	pending.mu.Unlock()
	b.S.audit(ctx, store.AuditEvent{Type: "device_update_failed", Actor: "agent",
		Meta: map[string]any{"device_id": id, "reason": reason}})
}

// UpdatePending dice si hay una actualización en curso para el equipo (para la consola).
func (s *Service) UpdatePending(deviceID string) bool {
	pending.mu.Lock()
	defer pending.mu.Unlock()
	p, ok := pending.m[deviceID]
	return ok && s.now().Before(p.until)
}

// UpdateMsg es la orden "actualizar" que recibe el servicio. El agente verifica la
// firma con su clave pública y que la versión sea mayor antes de instalar nada.
type UpdateMsg struct {
	Type    string `json:"type"` // "update"
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Sig     string `json:"sig"`
	URL     string `json:"url"`
	Token   string `json:"token"` // para la descarga (cabecera Authorization), un solo uso
}

const dlTokenTTL = 10 * time.Minute

// dlTokens son los permisos de descarga del binario (en memoria, un solo uso).
type dlTokens struct {
	mu sync.Mutex
	m  map[string]time.Time // hash → vencimiento
}

var downloads = &dlTokens{m: map[string]time.Time{}}

// signed guarda el último manifiesto firmado (se recalcula si cambia el .exe).
var signed struct {
	mu      sync.Mutex
	modTime time.Time
	size    int64
	version string
	m       update.Manifest
}

// LatestAgent devuelve el manifiesto del agente publicado. Si el servidor tiene su
// clave de firma (UPDATE_SIGNING_KEY), firma él mismo el .exe con la versión de
// OpenConnect.exe.version; si no, usa un OpenConnect.exe.json firmado aparte.
func (s *Service) LatestAgent() (update.Manifest, error) {
	if len(s.Cfg.UpdateSigningKey) == 32 {
		if m, err := s.signLocal(); err == nil {
			return m, nil
		}
	}
	m, err := update.Load(s.Cfg.AgentExePath)
	if err != nil {
		return m, ErrNoUpdate
	}
	return m, nil
}

func (s *Service) signLocal() (update.Manifest, error) {
	path := s.Cfg.AgentExePath
	vb, err := os.ReadFile(path + ".version")
	if err != nil {
		return update.Manifest{}, err
	}
	version := strings.TrimSpace(string(vb))
	st, err := os.Stat(path)
	if err != nil {
		return update.Manifest{}, err
	}
	signed.mu.Lock()
	defer signed.mu.Unlock()
	if signed.m.Valid() && signed.modTime.Equal(st.ModTime()) && signed.size == st.Size() && signed.version == version {
		return signed.m, nil
	}
	exe, err := os.ReadFile(path)
	if err != nil {
		return update.Manifest{}, err
	}
	m, err := update.Sign(s.Cfg.UpdateSigningKey, exe, version)
	if err != nil {
		return update.Manifest{}, err
	}
	signed.modTime, signed.size, signed.version, signed.m = st.ModTime(), st.Size(), version, m
	return m, nil
}

// UpdatePublicKey es la clave pública (hex) que reciben los agentes al instalarse, o
// "" si este servidor no firma actualizaciones.
func (s *Service) UpdatePublicKey() string {
	if len(s.Cfg.UpdateSigningKey) != 32 {
		return ""
	}
	pub := ed25519.NewKeyFromSeed(s.Cfg.UpdateSigningKey).Public().(ed25519.PublicKey)
	return hex.EncodeToString(pub)
}

// UpdateDevice manda la orden de actualizar al servicio del equipo.
func (s *Service) UpdateDevice(ctx context.Context, op *store.Operator, deviceID, ip string) error {
	dev, err := s.Store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	if dev.RevokedAt != nil {
		return ErrDeviceRevoked
	}
	m, err := s.LatestAgent()
	if err != nil {
		return err
	}
	if dev.AgentVersion != nil && *dev.AgentVersion == m.Version {
		return ErrUpToDate
	}
	if s.Presence == nil || !s.Presence.Online(dev.ID) {
		return ErrDeviceOffline
	}
	// Una sola actualización a la vez: dos órdenes seguidas podrían cruzarse al
	// reemplazar el programa.
	now := s.now()
	pending.mu.Lock()
	if p, ok := pending.m[dev.ID]; ok && now.Before(p.until) {
		pending.mu.Unlock()
		return ErrUpdatePending
	}
	pending.m[dev.ID] = pendingUpdate{to: m.Version, until: now.Add(pendingTTL)}
	pending.mu.Unlock()
	tok, err := tokens.New()
	if err != nil {
		return err
	}
	h, _ := tokens.Hash(tok)
	downloads.mu.Lock()
	for k, exp := range downloads.m {
		if now.After(exp) {
			delete(downloads.m, k)
		}
	}
	downloads.m[string(h)] = now.Add(dlTokenTTL)
	downloads.mu.Unlock()
	msg := UpdateMsg{Type: "update", Version: m.Version, SHA256: m.SHA256, Sig: m.Sig,
		URL: s.Cfg.OriginFor(s.deviceHost(dev.ID)) + "/api/device/agent", Token: tok}
	if !s.Presence.Send(dev.ID, msg) {
		pending.mu.Lock()
		delete(pending.m, dev.ID)
		pending.mu.Unlock()
		return ErrDeviceOffline
	}
	from := ""
	if dev.AgentVersion != nil {
		from = *dev.AgentVersion
	}
	s.audit(ctx, store.AuditEvent{Type: "device_update", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"device_id": dev.ID, "hostname": dev.Hostname, "from": from, "to": m.Version}})
	return nil
}

// ConsumeDownload valida el permiso de descarga (un solo uso).
func (s *Service) ConsumeDownload(token, ip string) error {
	if !s.publicAllowed(ip) {
		return ErrRateLimited
	}
	h, err := tokens.Hash(token)
	if err != nil {
		s.publicFail(ip)
		return ErrInvalidDLToken
	}
	downloads.mu.Lock()
	exp, ok := downloads.m[string(h)]
	delete(downloads.m, string(h))
	downloads.mu.Unlock()
	if !ok || s.now().After(exp) {
		s.publicFail(ip)
		return ErrInvalidDLToken
	}
	return nil
}
