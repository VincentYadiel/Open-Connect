package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"time"

	"soporte/server/internal/store"
)

// InventoryMinVersion es la primera versión del agente con inventario y servicios.
const InventoryMinVersion = "0.16.0"

// Tiempos de espera de la respuesta del equipo.
var (
	InventoryTimeout     = 40 * time.Second // PowerShell para el antivirus tarda unos segundos
	ServicesTimeout      = 20 * time.Second
	ServiceActionTimeout = 75 * time.Second // detener y arrancar: hasta 30 s cada uno en el equipo
)

// inventoryStale: al conectarse, se pide el inventario si el último tiene más que esto.
const inventoryStale = 12 * time.Hour

// Errores de los servicios.
var (
	ErrServiceNotFound   = errors.New("el servicio no existe")
	ErrServiceDenied     = errors.New("Windows no dejó hacerlo con ese servicio")
	ErrServiceProtected  = errors.New("es el servicio de Open Connect: detenerlo cortaría la conexión")
	ErrServiceDependents = errors.New("otros servicios en marcha dependen de él")
	ErrServiceDisabled   = errors.New("el servicio está deshabilitado")
	ErrServiceTimeout    = errors.New("el servicio no respondió a tiempo")
	ErrServiceFailed     = errors.New("no se pudo")
	ErrBadServiceAction  = errors.New("acción inválida")
)

// Disk es un disco fijo del equipo.
type Disk struct {
	Drive string `json:"drive"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"`
}

// Antivirus es un antivirus registrado en el Centro de seguridad de Windows.
type Antivirus struct {
	Name     string `json:"name"`
	Enabled  bool   `json:"enabled"`
	UpToDate bool   `json:"up_to_date"`
}

// Inventory es el inventario de un equipo (la IP pública es la de devices.last_ip).
type Inventory struct {
	OS        string      `json:"os"`
	OSVersion string      `json:"os_version"`
	OSBuild   string      `json:"os_build"`
	Model     string      `json:"model"`
	CPU       string      `json:"cpu"`
	Cores     uint32      `json:"cores"`
	RAM       uint64      `json:"ram"`
	Disks     []Disk      `json:"disks"`
	Antivirus []Antivirus `json:"antivirus"`
	Boot      int64       `json:"boot"` // ms Unix
	LocalIP   string      `json:"local_ip"`
}

// WinService es un servicio de Windows.
type WinService struct {
	Name    string `json:"name"`
	Display string `json:"display"`
	State   string `json:"state"` // running | stopped | starting | stopping | paused | other
	Start   string `json:"start"` // auto | delayed | manual | disabled | other
	PID     uint32 `json:"pid"`
}

var (
	serviceStates = map[string]bool{"running": true, "stopped": true, "starting": true, "stopping": true, "paused": true, "other": true}
	serviceStarts = map[string]bool{"auto": true, "delayed": true, "manual": true, "disabled": true, "other": true}
)

func validInventory(inv *Inventory) bool {
	var ok bool
	for _, p := range []*string{&inv.OS, &inv.OSVersion, &inv.OSBuild, &inv.Model, &inv.CPU} {
		if *p, ok = cleanText(*p, 256); !ok {
			return false
		}
	}
	if inv.LocalIP != "" {
		if _, err := netip.ParseAddr(inv.LocalIP); err != nil {
			return false
		}
	}
	if len(inv.Disks) > 32 || len(inv.Antivirus) > 8 || inv.Cores > 4096 || inv.RAM > maxProcMemory ||
		inv.Boot < 0 || inv.Boot > maxProcStarted {
		return false
	}
	for i := range inv.Disks {
		d := &inv.Disks[i]
		if d.Drive, ok = cleanText(d.Drive, 8); !ok || d.Free > d.Total || d.Total > 1<<60 {
			return false
		}
	}
	for i := range inv.Antivirus {
		if inv.Antivirus[i].Name, ok = cleanText(inv.Antivirus[i].Name, 256); !ok {
			return false
		}
	}
	if inv.Disks == nil {
		inv.Disks = []Disk{}
	}
	if inv.Antivirus == nil {
		inv.Antivirus = []Antivirus{}
	}
	return true
}

// inventoryDevice: el equipo existe, no está revocado, está en línea y su agente sabe.
func (s *Service) inventoryDevice(ctx context.Context, deviceID string) (*store.Device, error) {
	dev, err := s.Store.Device(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	if dev.RevokedAt != nil {
		return nil, ErrDeviceRevoked
	}
	if s.Presence == nil || !s.Presence.Online(dev.ID) {
		return nil, ErrDeviceOffline
	}
	if dev.AgentVersion == nil || !versionAtLeast(*dev.AgentVersion, InventoryMinVersion) {
		return nil, ErrAgentTooOld
	}
	return dev, nil
}

// RefreshInventory pide el inventario al equipo, lo valida y lo guarda.
func (s *Service) RefreshInventory(ctx context.Context, deviceID string) (*store.Device, error) {
	dev, err := s.inventoryDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	b, err := s.deviceRequestKind(ctx, dev.ID, "inventory", InventoryTimeout, map[string]any{"type": "inventory"})
	if err != nil {
		return nil, err
	}
	var r struct {
		Type      string     `json:"type"`
		Req       uint64     `json:"req"`
		Inventory *Inventory `json:"inventory,omitempty"`
		Error     string     `json:"error,omitempty"`
	}
	if strictDecode(b, &r) != nil || r.Type != "inventory_result" || r.Error != "" || r.Inventory == nil ||
		!validInventory(r.Inventory) {
		return nil, ErrDeviceBadReply
	}
	raw, err := json.Marshal(r.Inventory)
	if err != nil {
		return nil, err
	}
	if err := s.Store.SaveInventory(ctx, dev.ID, raw, s.now()); err != nil {
		return nil, err
	}
	return s.Store.Device(ctx, dev.ID)
}

// refreshInventoryIfStale: al conectarse el equipo, si su inventario es viejo (o no hay).
func (s *Service) refreshInventoryIfStale(id string) {
	ctx, cancel := context.WithTimeout(context.Background(), InventoryTimeout+5*time.Second)
	defer cancel()
	dev, err := s.Store.Device(ctx, id)
	if err != nil || dev.AgentVersion == nil || !versionAtLeast(*dev.AgentVersion, InventoryMinVersion) {
		return
	}
	if dev.InventoryAt != nil && s.now().Sub(*dev.InventoryAt) < inventoryStale {
		return
	}
	if _, err := s.RefreshInventory(ctx, id); err != nil && s.Log != nil {
		s.Log.Info("inventario: no se pudo actualizar", "device_id", id, "err", err)
	}
}

// ListServices pide los servicios al equipo.
func (s *Service) ListServices(ctx context.Context, deviceID string) ([]WinService, error) {
	dev, err := s.inventoryDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	b, err := s.deviceRequestKind(ctx, dev.ID, "services", ServicesTimeout, map[string]any{"type": "services"})
	if err != nil {
		return nil, err
	}
	var r struct {
		Type     string       `json:"type"`
		Req      uint64       `json:"req"`
		Services []WinService `json:"services,omitempty"`
		Error    string       `json:"error,omitempty"`
	}
	if strictDecode(b, &r) != nil || r.Type != "services_result" || r.Error != "" || len(r.Services) > 2048 {
		return nil, ErrDeviceBadReply
	}
	for i := range r.Services {
		sv := &r.Services[i]
		var ok1, ok2 bool
		sv.Name, ok1 = cleanText(sv.Name, 256)
		sv.Display, ok2 = cleanText(sv.Display, 256)
		if !ok1 || !ok2 || sv.Name == "" || !serviceStates[sv.State] || !serviceStarts[sv.Start] {
			return nil, ErrDeviceBadReply
		}
	}
	if r.Services == nil {
		r.Services = []WinService{}
	}
	return r.Services, nil
}

// validServiceName: lo que Windows acepta como nombre de servicio.
func validServiceName(n string) bool {
	if n == "" || len(n) > 256 {
		return false
	}
	for _, c := range n {
		if c < 0x20 || c == 0x7f || c == '/' || c == '\\' {
			return false
		}
	}
	return true
}

// ServiceAction inicia, detiene o reinicia un servicio (administradores y técnicos;
// decisión del usuario, 2026-12-21). Se audita siempre. Devuelve el estado final.
func (s *Service) ServiceAction(ctx context.Context, op *store.Operator, deviceID, name, action, ip string) (string, error) {
	if action != "start" && action != "stop" && action != "restart" || !validServiceName(name) {
		return "", ErrBadServiceAction
	}
	dev, err := s.inventoryDevice(ctx, deviceID)
	if err != nil {
		return "", err
	}
	b, err := s.deviceRequestKind(ctx, dev.ID, "service", ServiceActionTimeout,
		map[string]any{"type": "service", "name": name, "action": action})
	if err != nil {
		return "", err
	}
	var r struct {
		Type   string `json:"type"`
		Req    uint64 `json:"req"`
		OK     bool   `json:"ok"`
		State  string `json:"state,omitempty"`
		Reason string `json:"reason,omitempty"`
	}
	if strictDecode(b, &r) != nil || r.Type != "service_result" || (r.OK && !serviceStates[r.State]) {
		return "", ErrDeviceBadReply
	}
	meta := map[string]any{"device_id": dev.ID, "hostname": dev.Hostname, "service": name, "action": action}
	ev := store.AuditEvent{Type: "service_action", Actor: "operator:" + op.Username, OperatorID: &op.ID, IP: optIP(ip), Meta: meta}
	if r.OK {
		meta["state"] = r.State
		s.audit(ctx, ev)
		return r.State, nil
	}
	reasons := map[string]error{"not_found": ErrServiceNotFound, "denied": ErrServiceDenied, "protected": ErrServiceProtected,
		"dependents": ErrServiceDependents, "disabled": ErrServiceDisabled, "timeout": ErrServiceTimeout, "failed": ErrServiceFailed}
	res, ok := reasons[r.Reason]
	if !ok {
		return "", ErrDeviceBadReply
	}
	ev.Type = "service_action_failed"
	meta["reason"] = r.Reason
	s.audit(ctx, ev)
	return "", res
}
