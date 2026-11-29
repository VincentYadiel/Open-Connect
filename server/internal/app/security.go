package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"

	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// Ajustes de seguridad que edita un administrador: cierre por inactividad y redes que
// pueden abrir la consola. Se guardan en memoria unos segundos (así un cambio hecho
// por la línea de comandos, en otro proceso, se aplica enseguida).

const securityKey = "security"

// Límites del cierre por inactividad (minutos).
const (
	DefaultIdleMinutes = 10
	MinIdleMinutes     = 1
	MaxIdleMinutes     = 720
)

// securityCacheTTL: cada cuánto se vuelven a leer los ajustes de la BD.
const securityCacheTTL = 15 * time.Second

// MaxConsoleNetworks es el máximo de redes en la lista de la consola.
const MaxConsoleNetworks = 100

// SecuritySettings son los ajustes de seguridad. ConsoleNetworks vacía = la consola
// se abre desde cualquier red (además vale CONSOLE_ALLOWED_CIDRS del servidor).
type SecuritySettings struct {
	IdleMinutes     int      `json:"idle_minutes"`
	ConsoleNetworks []string `json:"console_networks"`
}

// parseNetworks valida y normaliza la lista (una IP sola vale como /32 o /128).
func parseNetworks(in []string) ([]string, []netip.Prefix, error) {
	if len(in) > MaxConsoleNetworks {
		return nil, nil, fmt.Errorf("como mucho %d redes", MaxConsoleNetworks)
	}
	var out []string
	var prefixes []netip.Prefix
	seen := map[string]bool{}
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		var p netip.Prefix
		if strings.Contains(v, "/") {
			pp, err := netip.ParsePrefix(v)
			if err != nil {
				return nil, nil, fmt.Errorf("red inválida: %q (usa por ejemplo 203.0.113.0/24 o una IP)", v)
			}
			p = pp.Masked()
		} else {
			a, err := netip.ParseAddr(v)
			if err != nil {
				return nil, nil, fmt.Errorf("red inválida: %q (usa por ejemplo 203.0.113.0/24 o una IP)", v)
			}
			a = a.Unmap()
			p = netip.PrefixFrom(a, a.BitLen())
		}
		if seen[p.String()] {
			continue
		}
		seen[p.String()] = true
		out = append(out, p.String())
		prefixes = append(prefixes, p)
	}
	return out, prefixes, nil
}

func defaultSecurity() SecuritySettings { return SecuritySettings{IdleMinutes: DefaultIdleMinutes} }

// Security devuelve los ajustes vigentes (los de por defecto si la BD falla).
func (s *Service) Security(ctx context.Context) SecuritySettings {
	s.secMu.RLock()
	cur, at := s.secCur, s.secAt
	s.secMu.RUnlock()
	if cur != nil && !s.now().Before(at) && s.now().Sub(at) < securityCacheTTL {
		return *cur
	}
	set := defaultSecurity()
	js, err := s.Store.Setting(ctx, securityKey)
	switch {
	case err == nil:
		if err := json.Unmarshal(js, &set); err != nil && s.Log != nil {
			s.Log.Error("ajustes de seguridad", "err", err)
		}
	case !errors.Is(err, store.ErrNotFound):
		if s.Log != nil {
			s.Log.Error("ajustes de seguridad", "err", err)
		}
		return set // sin guardar en memoria: se reintenta
	}
	if set.IdleMinutes < MinIdleMinutes || set.IdleMinutes > MaxIdleMinutes {
		set.IdleMinutes = DefaultIdleMinutes
	}
	nets, prefixes, err := parseNetworks(set.ConsoleNetworks)
	if err != nil {
		// Una lista inválida en la BD se ignora (y queda en el log).
		if s.Log != nil {
			s.Log.Error("redes de la consola", "err", err)
		}
		nets, prefixes = nil, nil
	}
	set.ConsoleNetworks = nets
	s.secMu.Lock()
	s.secCur, s.secAt, s.secNets = &set, s.now(), prefixes
	s.secMu.Unlock()
	return set
}

// ConsoleAllowed dice si una IP puede abrir la consola según la lista del panel
// (vacía = cualquiera). CONSOLE_ALLOWED_CIDRS lo revisa aparte la capa HTTP.
func (s *Service) ConsoleAllowed(ctx context.Context, ip string) bool {
	s.Security(ctx)
	s.secMu.RLock()
	nets := s.secNets
	s.secMu.RUnlock()
	if len(nets) == 0 {
		return true
	}
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range nets {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// IdleTimeout es el tiempo sin actividad después del que se cierra una sesión.
func (s *Service) IdleTimeout(ctx context.Context) time.Duration {
	return time.Duration(s.Security(ctx).IdleMinutes) * time.Minute
}

// UpdateSecurity guarda los ajustes de seguridad (solo administradores).
func (s *Service) UpdateSecurity(ctx context.Context, actor *store.Operator, set SecuritySettings, ip string) (SecuritySettings, error) {
	if !actor.IsAdmin() {
		return SecuritySettings{}, ErrForbidden
	}
	if set.IdleMinutes < MinIdleMinutes || set.IdleMinutes > MaxIdleMinutes {
		return SecuritySettings{}, Invalid("el cierre por inactividad va de 1 a 720 minutos")
	}
	nets, prefixes, err := parseNetworks(set.ConsoleNetworks)
	if err != nil {
		return SecuritySettings{}, Invalid(err.Error())
	}
	set.ConsoleNetworks = nets
	// No se puede guardar una lista que deje afuera a quien la está editando.
	if len(prefixes) > 0 {
		inside := false
		if a, perr := netip.ParseAddr(ip); perr == nil {
			for _, p := range prefixes {
				if p.Contains(a.Unmap()) {
					inside = true
				}
			}
		}
		if !inside {
			return SecuritySettings{}, Invalid(fmt.Sprintf("la lista no incluye tu red actual (%s): te dejaría afuera de la consola", ip))
		}
	}
	js, err := json.Marshal(set)
	if err != nil {
		return SecuritySettings{}, err
	}
	if err := s.Store.SaveSetting(ctx, securityKey, js, &actor.ID, s.now()); err != nil {
		return SecuritySettings{}, err
	}
	s.secMu.Lock()
	s.secCur, s.secAt, s.secNets = &set, s.now(), prefixes
	s.secMu.Unlock()
	s.audit(ctx, store.AuditEvent{Type: "security_updated", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"idle_minutes": set.IdleMinutes, "console_networks": set.ConsoleNetworks}})
	return set, nil
}

// MarkActivity anota actividad real en la sesión del token (acciones y la señal de
// la consola; el sondeo automático de las listas no llama acá).
func (s *Service) MarkActivity(ctx context.Context, token string) error {
	th, err := tokens.Hash(token)
	if err != nil {
		return ErrUnauthenticated
	}
	now := s.now()
	return s.Store.TouchOperatorSession(ctx, th, now, now.Add(-s.IdleTimeout(ctx)))
}

// IdleRemaining dice cuánto falta para que la sesión se cierre por inactividad.
func (s *Service) IdleRemaining(ctx context.Context, token string) (time.Duration, error) {
	th, err := tokens.Hash(token)
	if err != nil {
		return 0, ErrUnauthenticated
	}
	last, err := s.Store.SessionLastActivity(ctx, th)
	if errors.Is(err, store.ErrNotFound) {
		return 0, ErrUnauthenticated
	}
	if err != nil {
		return 0, err
	}
	left := last.Add(s.IdleTimeout(ctx)).Sub(s.now())
	if left < 0 {
		left = 0
	}
	return left, nil
}

// ClearConsoleNetworks vacía la lista de redes de la consola (comando de emergencia
// de la línea de comandos, si alguien quedó afuera).
func ClearConsoleNetworks(ctx context.Context, st *store.Store, now time.Time) error {
	set := defaultSecurity()
	if js, err := st.Setting(ctx, securityKey); err == nil {
		_ = json.Unmarshal(js, &set)
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	set.ConsoleNetworks = nil
	js, err := json.Marshal(set)
	if err != nil {
		return err
	}
	return st.SaveSetting(ctx, securityKey, js, nil, now)
}
