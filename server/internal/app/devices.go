package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"soporte/server/internal/presence"
	"soporte/server/internal/relay"
	"soporte/server/internal/store"
	"soporte/server/internal/terminal"
	"soporte/server/internal/tokens"
)

// Errores del acceso desatendido.
var (
	ErrInvalidEnroll = errors.New("instalador inválido, usado o vencido")
	ErrDeviceOffline = errors.New("el equipo no está en línea")
	ErrDeviceRevoked = errors.New("el equipo fue revocado")
	ErrDuplicateKey  = errors.New("esa clave ya está inscrita")
	ErrNotDevice     = errors.New("la sesión no es de un equipo instalado")
	ErrNotLive       = errors.New("la sesión no está en curso")
)

// SendSAS pide Ctrl+Alt+Supr en el equipo de una sesión de control en curso. Lo hace
// el servicio (SendSAS solo funciona desde un servicio), por la presencia.
func (s *Service) SendSAS(ctx context.Context, op *store.Operator, sessionID, ip string) error {
	ss, err := s.Store.Session(ctx, sessionID)
	if err != nil {
		return err
	}
	if ss.DeviceID == nil {
		return ErrNotDevice
	}
	if (ss.State != store.StateConsented && ss.State != store.StateActive) || s.Relay == nil || !s.Relay.Live(ss.ID) {
		return ErrNotLive
	}
	if s.Presence == nil || !s.Presence.Send(*ss.DeviceID, map[string]string{"type": "sas"}) {
		return ErrDeviceOffline
	}
	s.audit(ctx, store.AuditEvent{Type: "device_sas", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		SessionID: &ss.ID, IP: optIP(ip), Meta: map[string]any{"device_id": *ss.DeviceID}})
	return nil
}

// ConnectMsg es la orden "conectar" que recibe el servicio del equipo. El servicio
// lanza el proceso auxiliar en la sesión del usuario con estos datos.
type ConnectMsg struct {
	Type      string `json:"type"` // "connect"
	SessionID string `json:"session_id"`
	WSURL     string `json:"ws_url"`
	WSToken   string `json:"ws_token"`
	Operator  string `json:"operator"` // nombre visible del técnico (para el ícono)
}

// CreateInstaller genera un token de inscripción (un solo uso) para un cliente.
// El token en claro solo existe en el .exe que se descarga.
func (s *Service) CreateInstaller(ctx context.Context, op *store.Operator, clientID int64, ip string) (string, error) {
	if _, err := s.Store.Client(ctx, clientID); err != nil {
		return "", ErrUnknownClient
	}
	tok, err := tokens.New()
	if err != nil {
		return "", err
	}
	h, _ := tokens.Hash(tok)
	now := s.now()
	if err := s.Store.CreateEnrollment(ctx, h, clientID, op.ID, now, now.Add(s.Cfg.EnrollTTL)); err != nil {
		return "", err
	}
	s.audit(ctx, store.AuditEvent{Type: "installer_created", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"client_id": clientID, "ttl_s": int(s.Cfg.EnrollTTL.Seconds())}})
	return tok, nil
}

// CreateCompanyInstaller genera un token de inscripción (un solo uso) para una
// empresa: el equipo aparece como una PC con su propio nombre (hostname).
func (s *Service) CreateCompanyInstaller(ctx context.Context, op *store.Operator, company, ip string) (string, error) {
	tok, err := tokens.New()
	if err != nil {
		return "", err
	}
	h, _ := tokens.Hash(tok)
	now := s.now()
	if err := s.Store.CreateCompanyEnrollment(ctx, h, company, "", op.ID, now, now.Add(s.Cfg.EnrollTTL)); err != nil {
		return "", err
	}
	s.audit(ctx, store.AuditEvent{Type: "installer_created", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"company": company, "ttl_s": int(s.Cfg.EnrollTTL.Seconds())}})
	return tok, nil
}

// EnrollRequest son los datos del instalador al inscribir el equipo.
type EnrollRequest struct {
	Token     string
	PublicKey string // base64url sin relleno, 32 bytes
	Hostname  string
	WinUser   string
	Version   string
	// PrevDevice y PrevSig: reinstalación en la misma máquina (ver ReinstallMessage).
	PrevDevice string
	PrevSig    string
}

// Enroll inscribe un equipo con el token del instalador.
func (s *Service) Enroll(ctx context.Context, req EnrollRequest, ip string) (*store.Device, error) {
	if !s.publicAllowed(ip) {
		return nil, ErrRateLimited
	}
	req.Hostname, req.WinUser = strings.TrimSpace(req.Hostname), strings.TrimSpace(req.WinUser)
	pk, err := base64.RawURLEncoding.DecodeString(req.PublicKey)
	if err != nil || len(pk) != ed25519.PublicKeySize || !validHostname(req.Hostname) ||
		(req.WinUser != "" && !validWinUser(req.WinUser)) || !validVersion(req.Version) {
		return nil, ErrBadInput
	}
	th, err := tokens.Hash(req.Token)
	if err != nil {
		s.publicFail(ip)
		return nil, ErrInvalidEnroll
	}
	res, err := s.Store.Enroll(ctx, store.EnrollInput{TokenHash: th, PublicKey: pk, Hostname: req.Hostname,
		WinUser: req.WinUser, Version: req.Version, IP: ip, PrevDevice: s.provenDevice(ctx, req)}, s.now())
	switch {
	case errors.Is(err, store.ErrInstallerClosed):
		// El token es de verdad: no cuenta como intento fallido (varias PCs de la misma
		// oficina pueden probar un instalador vencido).
		s.audit(ctx, store.AuditEvent{Type: "device_enroll_failed", Actor: "agent", IP: optIP(ip),
			Meta: map[string]any{"hostname": req.Hostname, "reason": "installer_closed"}})
		return nil, ErrInvalidEnroll
	case errors.Is(err, store.ErrNotFound):
		s.publicFail(ip)
		s.audit(ctx, store.AuditEvent{Type: "device_enroll_failed", Actor: "agent", IP: optIP(ip)})
		return nil, ErrInvalidEnroll
	case errors.Is(err, store.ErrDuplicateKey):
		return nil, ErrDuplicateKey
	case err != nil:
		return nil, err
	}
	dev, opID := res.Device, res.OperatorID
	for _, old := range res.Replaced {
		if s.Presence != nil {
			s.Presence.Kick(old)
		}
		s.audit(ctx, store.AuditEvent{Type: "device_replaced", Actor: "agent", OperatorID: &opID, IP: optIP(ip),
			Meta: map[string]any{"device_id": old, "by": dev.ID, "hostname": dev.Hostname}})
	}
	meta := map[string]any{"device_id": dev.ID, "client_id": dev.ClientID, "hostname": dev.Hostname, "win_user": req.WinUser}
	if res.InstallerID != 0 {
		meta["installer_id"] = res.InstallerID
	}
	s.audit(ctx, store.AuditEvent{Type: "device_enrolled", Actor: "agent", OperatorID: &opID, IP: optIP(ip), Meta: meta})
	return dev, nil
}

// ListDevices devuelve los equipos con su estado en línea.
func (s *Service) ListDevices(ctx context.Context, clientID *int64) ([]*DeviceView, error) {
	devs, err := s.Store.ListDevices(ctx, clientID)
	if err != nil {
		return nil, err
	}
	out := make([]*DeviceView, 0, len(devs))
	for _, d := range devs {
		out = append(out, s.view(d))
	}
	return out, nil
}

// DeviceView es un equipo tal como lo ve la consola.
type DeviceView struct {
	*store.Device
	Online bool `json:"online"`
	// Moving: la última vez se conectó por un nombre viejo del servidor (mudanza en curso).
	Moving bool `json:"moving,omitempty"`
	// Updating: hay una actualización en curso (la consola desactiva el botón).
	Updating bool `json:"updating,omitempty"`
}

func (s *Service) view(d *store.Device) *DeviceView {
	return &DeviceView{Device: d, Online: d.RevokedAt == nil && s.Presence != nil && s.Presence.Online(d.ID),
		Updating: s.UpdatePending(d.ID), Moving: d.RevokedAt == nil && d.LastHost != "" && d.LastHost != s.Cfg.PublicHost}
}

// ConnectDevice abre (o retoma) una sesión de control con un equipo inscrito.
func (s *Service) ConnectDevice(ctx context.Context, op *store.Operator, deviceID, ip string) (*store.SupportSession, error) {
	dev, err := s.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if dev.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	// Sin presencia no se entra, ni siquiera a una sesión que siga viva: si el servicio
	// se detuvo o se desinstaló, el acceso se corta aunque el auxiliar siga corriendo.
	if s.Presence == nil || !s.Presence.Online(dev.ID) {
		if dev.LiveSessionID != nil {
			s.endDeviceSession(ctx, *dev.LiveSessionID, "device_offline")
		}
		return nil, ErrDeviceOffline
	}
	// Si ya hay una sesión conectada con ese equipo, se retoma (el visor se vuelve a unir).
	if dev.LiveSessionID != nil && s.Relay != nil && s.Relay.Live(*dev.LiveSessionID) {
		ss, err := s.Store.Session(ctx, *dev.LiveSessionID)
		if err == nil && ss.State != store.StateRedeemed && ss.CreatedBy == op.ID {
			return ss, nil
		}
	}
	ws, err := tokens.New()
	if err != nil {
		return nil, err
	}
	wh, _ := tokens.Hash(ws)
	now := s.now()
	ss, err := s.Store.CreateDeviceSession(ctx, dev.ID, op.ID, now, wh, now.Add(s.Cfg.DeviceWSTokenTTL()))
	if errors.Is(err, store.ErrDeviceRevoked) {
		return nil, ErrDeviceRevoked
	}
	if err != nil {
		return nil, err
	}
	msg := ConnectMsg{Type: "connect", SessionID: ss.ID, WSURL: s.Cfg.AgentWSURLFor(s.deviceHost(dev.ID)), WSToken: ws, Operator: op.Name()}
	if !s.Presence.Send(dev.ID, msg) {
		s.endInStore(ctx, ss.ID, "device_offline", "system", nil, "")
		return nil, ErrDeviceOffline
	}
	s.audit(ctx, store.AuditEvent{Type: "device_connect", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		SessionID: &ss.ID, IP: optIP(ip), Meta: map[string]any{"device_id": dev.ID, "hostname": dev.Hostname}})
	return ss, nil
}

// RevokeDevice revoca un equipo: corta su conexión y su sesión, y su clave deja de valer.
func (s *Service) RevokeDevice(ctx context.Context, op *store.Operator, deviceID, ip string) error {
	dev, err := s.Store.Device(ctx, deviceID)
	if err != nil {
		return err
	}
	if err := s.Store.RevokeDevice(ctx, dev.ID, s.now()); err != nil {
		return err
	}
	if s.Presence != nil {
		s.Presence.Kick(dev.ID)
	}
	if s.Terminals != nil {
		s.Terminals.CloseDevice(dev.ID, terminal.ReasonDeviceOffline)
	}
	if dev.LiveSessionID != nil {
		if s.Relay == nil || !s.Relay.End(*dev.LiveSessionID, relay.ReasonOperator, "operator:"+op.Username) {
			s.endInStore(ctx, *dev.LiveSessionID, relay.ReasonOperator, "operator:"+op.Username, &op.ID, ip)
		}
	}
	s.audit(ctx, store.AuditEvent{Type: "device_revoked", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"device_id": dev.ID, "hostname": dev.Hostname}})
	return nil
}

// endDeviceSession termina la sesión de control de un equipo, esté viva en el relay
// (avisa al visor y al auxiliar) o solo en la base.
func (s *Service) endDeviceSession(ctx context.Context, sessionID, reason string) {
	if s.Relay != nil && s.Relay.End(sessionID, reason, "system") {
		return
	}
	s.endInStore(ctx, sessionID, reason, "system", nil, "")
}

func validVersion(v string) bool {
	if len(v) > 32 {
		return false
	}
	for _, r := range v {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r == '.' || r == '-' || r == '+') {
			return false
		}
	}
	return true
}

// PresenceBackend conecta la presencia con la base de datos y la auditoría.
type PresenceBackend struct{ S *Service }

var _ presence.Backend = PresenceBackend{}

// PublicKey devuelve la clave de un equipo no revocado.
func (b PresenceBackend) PublicKey(ctx context.Context, id string) (ed25519.PublicKey, error) {
	d, err := b.S.Store.Device(ctx, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && d.RevokedAt != nil) {
		return nil, presence.ErrUnknownDevice
	}
	if err != nil {
		return nil, err
	}
	return ed25519.PublicKey(d.PublicKey), nil
}

func cleanUser(u string) string {
	u = strings.TrimSpace(u)
	if u != "" && !validWinUser(u) {
		return ""
	}
	return u
}

// Online anota la conexión del equipo.
func (b PresenceBackend) Online(ctx context.Context, id, ip string, st presence.Status) {
	updateDone(id, st.Version)
	if err := b.S.Store.TouchDevice(ctx, id, b.S.now(), ip, cleanUser(st.User), st.Version); err != nil && b.S.Log != nil {
		b.S.Log.Error("equipo en línea", "device_id", id, "err", err)
	}
	b.S.audit(ctx, store.AuditEvent{Type: "device_online", Actor: "agent", IP: optIP(ip),
		Meta: map[string]any{"device_id": id, "win_user": cleanUser(st.User), "version": st.Version}})
}

// Ready: el equipo ya está en línea y recibió "ok". Si el programa del código acaba
// de instalarse, su sesión la atiende ahora el servicio (como SYSTEM: ve la pantalla
// de bloqueo y el UAC) en vez del programa del usuario.
func (b PresenceBackend) Ready(ctx context.Context, id string) {
	s := b.S
	// Inventario: si el último es viejo (o no hay), se pide en segundo plano.
	go s.refreshInventoryIfStale(id)
	// La marca vigente (nombre e ícono): el agente la aplica si cambió.
	if s.Presence != nil {
		s.Presence.Send(id, brandMsg(s.Brand(ctx)))
	}
	// Si entró por un nombre viejo del servidor, que se mude.
	b.checkHost(ctx, id)
	ws, err := tokens.New()
	if err != nil {
		return
	}
	wh, _ := tokens.Hash(ws)
	now := s.now()
	ss, err := s.Store.TakeHandoffSession(ctx, id, now, wh, now.Add(s.Cfg.DeviceWSTokenTTL()))
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) && s.Log != nil {
			s.Log.Error("entregar sesión al equipo", "device_id", id, "err", err)
		}
		return
	}
	msg := ConnectMsg{Type: "connect", SessionID: ss.ID, WSURL: s.Cfg.AgentWSURLFor(s.deviceHost(id)), WSToken: ws, Operator: ss.OperatorName}
	if s.Presence == nil || !s.Presence.Send(id, msg) {
		s.endInStore(ctx, ss.ID, "device_offline", "system", nil, "")
		return
	}
	s.audit(ctx, store.AuditEvent{Type: "device_connect", Actor: "system", SessionID: &ss.ID,
		Meta: map[string]any{"device_id": id, "via": "code"}})
}

// MoveMsg le pide al equipo que se mude al nombre actual del servidor (se conectó
// por uno viejo). El agente prueba conectarse ahí antes de guardarlo.
type MoveMsg struct {
	Type   string `json:"type"` // "move"
	Server string `json:"server"`
}

// deviceHost es el nombre del servidor por el que está conectado el equipo: las
// órdenes (conectar, actualizar) usan ese nombre, así no fallan a mitad de una mudanza.
func (s *Service) deviceHost(id string) string {
	if s.Presence != nil {
		if h := s.Presence.HostOf(id); h != "" {
			return h
		}
	}
	return s.Cfg.PublicHost
}

// checkHost anota por qué nombre se conectó el equipo; si fue por uno viejo, le pide
// mudarse; si acaba de llegar al nombre nuevo, lo deja en la auditoría.
func (b PresenceBackend) checkHost(ctx context.Context, id string) {
	s := b.S
	host := s.deviceHost(id)
	prev, err := s.Store.SetDeviceHost(ctx, id, host)
	if err != nil && s.Log != nil {
		s.Log.Error("nombre del servidor del equipo", "device_id", id, "err", err)
	}
	if host != s.Cfg.PublicHost {
		if s.Presence != nil {
			s.Presence.Send(id, MoveMsg{Type: "move", Server: s.Cfg.PublicOrigin()})
		}
		return
	}
	if prev != "" && prev != host {
		s.audit(ctx, store.AuditEvent{Type: "device_moved", Actor: "agent",
			Meta: map[string]any{"device_id": id, "from": prev, "to": host}})
	}
}

// Status actualiza el usuario o la versión que reporta el equipo.
func (b PresenceBackend) Status(ctx context.Context, id string, st presence.Status) {
	updateDone(id, st.Version)
	if err := b.S.Store.TouchDevice(ctx, id, b.S.now(), "", cleanUser(st.User), st.Version); err != nil && b.S.Log != nil {
		b.S.Log.Error("estado del equipo", "device_id", id, "err", err)
	}
}

// ConnectFailed termina la sesión que el equipo no pudo abrir. Solo vale para una
// sesión de ese mismo equipo que todavía espera al proceso auxiliar.
func (b PresenceBackend) ConnectFailed(ctx context.Context, id, sessionID, reason string) {
	ss, err := b.S.Store.Session(ctx, sessionID)
	if err != nil || ss.DeviceID == nil || *ss.DeviceID != id || ss.State != store.StateRedeemed {
		return
	}
	end := "device_launch_failed"
	if reason == "no_user" {
		end = "device_no_user"
	}
	// Si el técnico ya abrió el visor, el relay lo avisa y persiste el fin.
	if b.S.Relay != nil && b.S.Relay.End(sessionID, end, "agent") {
		return
	}
	b.S.endInStore(ctx, sessionID, end, "agent", nil, "")
}

// Uninstalled revoca el equipo que avisó que se desinstala y corta su sesión.
func (b PresenceBackend) Uninstalled(ctx context.Context, id string) {
	d, err := b.S.Store.Device(ctx, id)
	if err != nil {
		return
	}
	if err := b.S.Store.RevokeDevice(ctx, id, b.S.now()); err != nil && !errors.Is(err, store.ErrNotFound) {
		if b.S.Log != nil {
			b.S.Log.Error("revocar equipo desinstalado", "device_id", id, "err", err)
		}
		return
	}
	if d.LiveSessionID != nil {
		b.S.endDeviceSession(ctx, *d.LiveSessionID, "device_uninstalled")
	}
	b.S.audit(ctx, store.AuditEvent{Type: "device_uninstalled", Actor: "agent",
		Meta: map[string]any{"device_id": id, "hostname": d.Hostname}})
}

// Offline anota la última conexión y corta la sesión de control en curso: sin el
// servicio en línea (detenido, desinstalado o sin red) no debe quedar acceso.
func (b PresenceBackend) Offline(ctx context.Context, id string) {
	d, err := b.S.Store.Device(ctx, id)
	if err != nil {
		return
	}
	if d.LiveSessionID != nil {
		b.S.endDeviceSession(ctx, *d.LiveSessionID, "device_offline")
	}
	if b.S.Terminals != nil {
		b.S.Terminals.CloseDevice(id, terminal.ReasonDeviceOffline)
	}
	user := ""
	if d.WinUser != nil {
		user = *d.WinUser
	}
	_ = b.S.Store.TouchDevice(ctx, id, b.S.now(), "", user, "")
	b.S.audit(ctx, store.AuditEvent{Type: "device_offline", Actor: "agent", Meta: map[string]any{"device_id": id}})
}

// AuthFailed audita un intento de autenticación de equipo fallido.
//
// No cuenta en los límites por IP: la firma Ed25519 no se puede adivinar, y una PC con
// una instalación vieja o revocada que reintenta bloquearía a todas las PCs y clientes
// que salen por la misma IP (una oficina). Para no llenar la auditoría, se registra a lo
// sumo una vez por hora por IP y motivo.
func (b PresenceBackend) AuthFailed(ctx context.Context, ip, reason string) {
	now := b.S.now()
	key := ip + "|" + reason
	b.S.authFailMu.Lock()
	if b.S.authFailAt == nil {
		b.S.authFailAt = map[string]time.Time{}
	}
	last, ok := b.S.authFailAt[key]
	if !ok || now.Sub(last) >= time.Hour {
		b.S.authFailAt[key] = now
		for k, t := range b.S.authFailAt {
			if now.Sub(t) >= time.Hour && k != key {
				delete(b.S.authFailAt, k)
			}
		}
	}
	b.S.authFailMu.Unlock()
	if ok && now.Sub(last) < time.Hour {
		return
	}
	b.S.audit(ctx, store.AuditEvent{Type: "device_auth_failed", Actor: "agent", IP: optIP(ip),
		Meta: map[string]any{"reason": reason}})
}
