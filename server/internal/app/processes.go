package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"soporte/server/internal/presence"
	"soporte/server/internal/store"
)

// ProcessesMinVersion es la primera versión del agente que lista y termina procesos.
const ProcessesMinVersion = "0.15.0"

// Errores de los procesos de un equipo.
var (
	ErrAgentTooOld      = errors.New("el agente del equipo es anterior a " + ProcessesMinVersion)
	ErrDeviceTimeout    = errors.New("el equipo no respondió a tiempo")
	ErrDeviceBadReply   = errors.New("el equipo respondió algo inválido")
	ErrProcessNotFound  = errors.New("el proceso ya no existe")
	ErrProcessCritical  = errors.New("es un proceso crítico de Windows")
	ErrProcessDenied    = errors.New("Windows no dejó terminar el proceso")
	ErrProcessKillError = errors.New("no se pudo terminar el proceso")
	ErrDeviceBusy       = errors.New("el equipo está respondiendo otro pedido")
)

// ProcessTimeout: cuánto se espera la respuesta del equipo (la lista tarda ~0,5 s en
// medir la CPU; el resto es red).
var ProcessTimeout = 15 * time.Second

// Límites de lo que se acepta del equipo.
const (
	maxProcesses   = 4096
	maxProcName    = 260
	maxProcPath    = 1024
	maxProcUser    = 256
	maxProcStarted = 1 << 53 // milisegundos Unix (cabe exacto en un número de JavaScript)
	maxProcMemory  = 1 << 50
)

// Process es un proceso del equipo, tal como lo ve la consola.
type Process struct {
	PID     uint32  `json:"pid"`
	PPID    uint32  `json:"ppid"`
	Name    string  `json:"name"`
	Path    string  `json:"path,omitempty"`
	User    string  `json:"user,omitempty"`
	Session int64   `json:"session"` // sesión de Windows (0 = servicios); -1 si no se sabe
	Memory  uint64  `json:"memory"`  // bytes (conjunto de trabajo privado)
	CPU     float64 `json:"cpu"`     // % del total del equipo
	Started int64   `json:"started"` // ms Unix; 0 si no se sabe
}

// ProcessSummary es el uso total del equipo.
type ProcessSummary struct {
	CPU      float64 `json:"cpu"`
	MemUsed  uint64  `json:"mem_used"`
	MemTotal uint64  `json:"mem_total"`
	CPUs     int     `json:"cpus"`
}

// ProcessList es la respuesta para la consola.
type ProcessList struct {
	Processes []Process      `json:"processes"`
	Summary   ProcessSummary `json:"summary"`
	At        time.Time      `json:"at"`
}

type processesReply struct {
	Type      string         `json:"type"`
	Req       uint64         `json:"req"`
	Processes []Process      `json:"processes"`
	Summary   ProcessSummary `json:"summary"`
	Error     string         `json:"error,omitempty"`
}

type killReply struct {
	Type   string `json:"type"`
	Req    uint64 `json:"req"`
	OK     bool   `json:"ok"`
	Reason string `json:"reason,omitempty"` // not_found | denied | critical | failed
	Name   string `json:"name,omitempty"`
	Path   string `json:"path,omitempty"`
}

// deviceBusy: un pedido de procesos a la vez por equipo (varias consolas abiertas en
// la misma PC esperan su turno en lugar de apilarse en el equipo).
var deviceBusy = struct {
	mu sync.Mutex
	m  map[string]chan struct{}
}{m: map[string]chan struct{}{}}

func lockDevice(ctx context.Context, id string) (func(), error) {
	deviceBusy.mu.Lock()
	ch, ok := deviceBusy.m[id]
	if !ok {
		ch = make(chan struct{}, 1)
		deviceBusy.m[id] = ch
	}
	deviceBusy.mu.Unlock()
	select {
	case ch <- struct{}{}:
		return func() { <-ch }, nil
	case <-ctx.Done():
		return nil, ErrDeviceBusy
	}
}

// processDevice comprueba que se le puedan pedir procesos al equipo.
func (s *Service) processDevice(ctx context.Context, deviceID string) (*store.Device, error) {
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
	if dev.AgentVersion == nil || !versionAtLeast(*dev.AgentVersion, ProcessesMinVersion) {
		return nil, ErrAgentTooOld
	}
	return dev, nil
}

func (s *Service) deviceRequest(ctx context.Context, deviceID string, msg map[string]any) ([]byte, error) {
	return s.deviceRequestKind(ctx, deviceID, "processes", ProcessTimeout, msg)
}

// deviceRequestKind manda un pedido al equipo y espera la respuesta: uno a la vez por
// equipo y por clase de pedido (reiniciar un servicio no frena la lista de procesos).
func (s *Service) deviceRequestKind(ctx context.Context, deviceID, kind string, timeout time.Duration, msg map[string]any) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	unlock, err := lockDevice(ctx, deviceID+"|"+kind)
	if err != nil {
		return nil, err
	}
	defer unlock()
	b, err := s.Presence.Request(ctx, deviceID, msg)
	switch {
	case errors.Is(err, presence.ErrOffline):
		return nil, ErrDeviceOffline
	case errors.Is(err, context.DeadlineExceeded):
		return nil, ErrDeviceTimeout
	}
	return b, err
}

func strictDecode(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("datos sobrantes")
	}
	return nil
}

// cleanText deja un texto del equipo apto para mostrar: UTF-8 válido, sin caracteres
// de control y como mucho max bytes. ok es false si no cumple (se rechaza la lista).
func cleanText(v string, max int) (string, bool) {
	if len(v) > max || !utf8.ValidString(v) {
		return "", false
	}
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, v), true
}

func validProcesses(r *processesReply) bool {
	if len(r.Processes) > maxProcesses {
		return false
	}
	sm := r.Summary
	if sm.CPU < 0 || sm.CPU > 100 || sm.MemUsed > maxProcMemory || sm.MemTotal > maxProcMemory ||
		sm.MemUsed > sm.MemTotal || sm.CPUs < 1 || sm.CPUs > 4096 {
		return false
	}
	for i := range r.Processes {
		p := &r.Processes[i]
		var ok1, ok2, ok3 bool
		p.Name, ok1 = cleanText(p.Name, maxProcName)
		p.Path, ok2 = cleanText(p.Path, maxProcPath)
		p.User, ok3 = cleanText(p.User, maxProcUser)
		if !ok1 || !ok2 || !ok3 || p.Name == "" || p.CPU < 0 || p.CPU > 100 || p.Memory > maxProcMemory ||
			p.Started < 0 || p.Started > maxProcStarted || p.Session < -1 || p.Session > 1<<32 {
			return false
		}
	}
	return true
}

// ListProcesses pide la lista de procesos al servicio del equipo (por la presencia).
// No se audita, como los listados de carpetas.
func (s *Service) ListProcesses(ctx context.Context, deviceID string) (*ProcessList, error) {
	dev, err := s.processDevice(ctx, deviceID)
	if err != nil {
		return nil, err
	}
	b, err := s.deviceRequest(ctx, dev.ID, map[string]any{"type": "processes"})
	if err != nil {
		return nil, err
	}
	var r processesReply
	if strictDecode(b, &r) != nil || r.Type != "processes_result" {
		return nil, ErrDeviceBadReply
	}
	if r.Error != "" {
		if s.Log != nil {
			s.Log.Warn("procesos: el equipo no pudo listarlos", "device_id", dev.ID, "error", truncate(r.Error, 200))
		}
		return nil, ErrDeviceBadReply
	}
	if !validProcesses(&r) {
		return nil, ErrDeviceBadReply
	}
	if r.Processes == nil {
		r.Processes = []Process{}
	}
	return &ProcessList{Processes: r.Processes, Summary: r.Summary, At: s.now()}, nil
}

// KillProcess pide terminar un proceso. started (ms Unix, el de la lista) evita
// terminar otro proceso que haya tomado el mismo PID. Se audita siempre, salga bien
// o mal.
func (s *Service) KillProcess(ctx context.Context, op *store.Operator, deviceID string, pid uint32, started int64, ip string) error {
	dev, err := s.processDevice(ctx, deviceID)
	if err != nil {
		return err
	}
	if pid == 0 || started < 0 || started > maxProcStarted {
		return ErrProcessNotFound
	}
	b, err := s.deviceRequest(ctx, dev.ID, map[string]any{"type": "kill", "pid": pid, "started": started})
	if err != nil {
		return err
	}
	var r killReply
	if strictDecode(b, &r) != nil || r.Type != "kill_result" {
		return ErrDeviceBadReply
	}
	name, ok1 := cleanText(r.Name, maxProcName)
	path, ok2 := cleanText(r.Path, maxProcPath)
	if !ok1 || !ok2 {
		return ErrDeviceBadReply
	}
	meta := map[string]any{"device_id": dev.ID, "hostname": dev.Hostname, "pid": pid, "name": name}
	if path != "" {
		meta["path"] = path
	}
	ev := store.AuditEvent{Type: "process_killed", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: meta}
	if r.OK {
		s.audit(ctx, ev)
		return nil
	}
	var res error
	switch r.Reason {
	case "not_found":
		res = ErrProcessNotFound
	case "critical":
		res = ErrProcessCritical
	case "denied":
		res = ErrProcessDenied
	case "failed":
		res = ErrProcessKillError
	default:
		return ErrDeviceBadReply
	}
	ev.Type = "process_kill_failed"
	meta["reason"] = r.Reason
	s.audit(ctx, ev)
	return res
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
