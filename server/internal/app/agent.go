package app

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// ErrInvalidTicket indica un ticket o token inexistente, usado o vencido.
var ErrInvalidTicket = errors.New("ticket inválido o vencido")

// ErrBadInput indica datos del agente con formato inválido.
var ErrBadInput = errors.New("datos inválidos")

// Handshake es la respuesta al agente: un token WS de 30 s y un solo uso.
type Handshake struct {
	SessionID string
	WSToken   string
	ExpiresAt time.Time
}

// AgentHandshake canjea el ticket del agente por un token WS y registra el equipo.
func (s *Service) AgentHandshake(ctx context.Context, ticket, hostname, username, ip string) (*Handshake, error) {
	return s.PlatformHandshake(ctx, ticket, hostname, username, "", ip)
}

// PlatformHandshake es AgentHandshake con la plataforma del agente: "" o "windows" (el
// programa de Windows) o "android" (la app; hostname es el modelo del teléfono).
func (s *Service) PlatformHandshake(ctx context.Context, ticket, hostname, username, platform, ip string) (*Handshake, error) {
	now := s.now()
	if platform == "" {
		platform = "windows"
	}
	if platform != "windows" && platform != "android" && platform != "macos" {
		return nil, ErrBadInput
	}
	if !s.publicAllowed(ip) {
		return nil, ErrRateLimited
	}
	hostname, username = strings.TrimSpace(hostname), strings.TrimSpace(username)
	if !validHostname(hostname) || !validWinUser(username) {
		return nil, ErrBadInput
	}
	th, err := tokens.Hash(ticket)
	if err != nil {
		s.publicFail(ip)
		return nil, ErrInvalidTicket
	}
	ws, err := tokens.New()
	if err != nil {
		return nil, err
	}
	wh, _ := tokens.Hash(ws)
	exp := now.Add(s.Cfg.WSTokenTTL)
	id, err := s.Store.ConsumePlatformTicket(ctx, th, now, hostname, username, platform, wh, exp)
	if errors.Is(err, store.ErrNotFound) {
		s.publicFail(ip)
		s.audit(ctx, store.AuditEvent{Type: "agent_handshake_failed", Actor: "agent", IP: optIP(ip)})
		return nil, ErrInvalidTicket
	}
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "agent_handshake", Actor: "agent", SessionID: &id, IP: optIP(ip),
		Meta: map[string]any{"hostname": hostname, "win_user": username, "platform": platform}})
	return &Handshake{SessionID: id, WSToken: ws, ExpiresAt: exp}, nil
}

// ConsumeWSToken valida el token WS del agente (un solo uso).
func (s *Service) ConsumeWSToken(ctx context.Context, token string) (string, error) {
	h, err := tokens.Hash(token)
	if err != nil {
		return "", ErrInvalidTicket
	}
	id, err := s.Store.ConsumeWSToken(ctx, h, s.now())
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrInvalidTicket
	}
	return id, err
}

// validHostname: nombre NetBIOS/DNS de Windows (hasta 63, letras, dígitos, - _ .).
func validHostname(h string) bool {
	if h == "" || len(h) > 63 {
		return false
	}
	for _, c := range h {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// validWinUser: usuario de Windows (puede incluir DOMINIO\), sin caracteres de control
// ni símbolos que Windows prohíbe. Se muestra en la consola con textContent.
func validWinUser(u string) bool {
	if u == "" || !utf8.ValidString(u) || utf8.RuneCountInString(u) > 104 {
		return false
	}
	for _, c := range u {
		if unicode.IsControl(c) || strings.ContainsRune(`"/[]:|<>+=;,?*@`, c) {
			return false
		}
	}
	return true
}
