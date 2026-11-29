package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/notify"
	"soporte/server/internal/store"
)

// Avisos por webhook: los generales (los configura un administrador) reciben todos;
// el webhook propio de cada usuario recibe sus inicios de sesión nuevos. Se mandan en
// segundo plano con reintentos; el resultado queda en el webhook (sin la URL).

var (
	ErrWebhookNotFound = errors.New("el webhook no existe")
	// ErrNoSender: el servidor no tiene envío de avisos (solo en pruebas).
	ErrNoSender = errors.New("los avisos no están disponibles en este servidor")
)

// webhookAAD separa el cifrado de las URLs del de los secretos TOTP.
var webhookAAD = []byte("webhook-url")

// Reintentos de un envío (además del primero).
var notifyRetries = []time.Duration{2 * time.Second, 10 * time.Second}

func validWebhookName(n string) bool {
	return ValidDisplayName(n) && len([]rune(n)) <= 60
}

func (s *Service) sealURL(raw string) (enc []byte, hint string, err error) {
	u, err := notify.CheckURL(raw, s.Cfg.WebhookAllowPrivate)
	if err != nil {
		return nil, "", Invalid(err.Error())
	}
	enc, err = auth.Seal(s.Cfg.TOTPEncKey, []byte(u.String()), webhookAAD)
	return enc, notify.Hint(u), err
}

// ListWebhooks devuelve los webhooks generales (solo administradores).
func (s *Service) ListWebhooks(ctx context.Context, actor *store.Operator) ([]*store.Webhook, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	return s.Store.ListWebhooks(ctx, nil)
}

// AddWebhook agrega un webhook general.
func (s *Service) AddWebhook(ctx context.Context, actor *store.Operator, name, kind, rawURL, ip string) (*store.Webhook, error) {
	if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	name = strings.TrimSpace(name)
	if !validWebhookName(name) {
		return nil, Invalid("el nombre admite de 1 a 60 caracteres, sin < ni >")
	}
	if !notify.ValidKind(kind) {
		return nil, Invalid("tipo de webhook inválido")
	}
	enc, hint, err := s.sealURL(rawURL)
	if err != nil {
		return nil, err
	}
	w, err := s.Store.AddWebhook(ctx, name, kind, enc, hint, s.now())
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_added", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"name": name, "kind": kind, "url": hint}})
	return w, nil
}

// DeleteWebhook borra un webhook general.
func (s *Service) DeleteWebhook(ctx context.Context, actor *store.Operator, id int64, ip string) error {
	if !actor.IsAdmin() {
		return ErrForbidden
	}
	w, err := s.Store.Webhook(ctx, id)
	if err != nil || w.OperatorID != nil {
		return ErrWebhookNotFound
	}
	if err := s.Store.DeleteWebhook(ctx, id, nil); err != nil {
		return ErrWebhookNotFound
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_removed", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"name": w.Name, "url": w.URLHint}})
	return nil
}

// MyWebhook devuelve el webhook propio del usuario (nil si no tiene).
func (s *Service) MyWebhook(ctx context.Context, op *store.Operator) (*store.Webhook, error) {
	list, err := s.Store.ListWebhooks(ctx, &op.ID)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return list[0], nil
}

// SetMyWebhook pone el webhook propio del usuario.
func (s *Service) SetMyWebhook(ctx context.Context, op *store.Operator, kind, rawURL, ip string) (*store.Webhook, error) {
	if !notify.ValidKind(kind) {
		return nil, Invalid("tipo de webhook inválido")
	}
	enc, hint, err := s.sealURL(rawURL)
	if err != nil {
		return nil, err
	}
	w, err := s.Store.SetUserWebhook(ctx, op.ID, kind, enc, hint, s.now())
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_added", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"name": "propio", "kind": kind, "url": hint}})
	return w, nil
}

// DeleteMyWebhook quita el webhook propio.
func (s *Service) DeleteMyWebhook(ctx context.Context, op *store.Operator, ip string) error {
	if err := s.Store.DeleteWebhook(ctx, 0, &op.ID); err != nil {
		return ErrWebhookNotFound
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_removed", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"name": "propio"}})
	return nil
}

// TestWebhook manda un aviso de prueba y espera el resultado. mine: el webhook
// propio de actor; si no, el general id (solo administradores).
func (s *Service) TestWebhook(ctx context.Context, actor *store.Operator, id int64, mine bool) error {
	var w *store.Webhook
	var err error
	if mine {
		w, err = s.MyWebhook(ctx, actor)
	} else {
		if !actor.IsAdmin() {
			return ErrForbidden
		}
		w, err = s.Store.Webhook(ctx, id)
		if err == nil && w.OperatorID != nil {
			w = nil
		}
	}
	if err != nil || w == nil {
		return ErrWebhookNotFound
	}
	if s.Sender == nil {
		return ErrNoSender
	}
	m := s.message(ctx, "test", "Aviso de prueba", fmt.Sprintf("%s probó este webhook desde la consola.", actor.Name()), nil)
	if err := s.deliverOnce(ctx, w, m); err != nil {
		return Invalid("el webhook no respondió bien: " + err.Error())
	}
	return nil
}

// message arma un aviso con el nombre de la marca.
func (s *Service) message(ctx context.Context, event, title, text string, data map[string]any) notify.Message {
	return notify.Message{Event: event, Product: s.Brand(ctx).ProductName(), Title: title, Text: text, At: s.now(), Data: data}
}

// deliverOnce manda un aviso a un webhook y anota el resultado.
func (s *Service) deliverOnce(ctx context.Context, w *store.Webhook, m notify.Message) error {
	raw, err := auth.Open(s.Cfg.TOTPEncKey, w.URLEnc, webhookAAD)
	if err != nil {
		return errors.New("no se pudo descifrar la dirección (¿cambió TOTP_ENC_KEY?)")
	}
	body, err := notify.Body(w.Kind, m)
	if err != nil {
		return err
	}
	err = s.Sender.Post(ctx, string(raw), body)
	errText := ""
	if err != nil {
		errText = err.Error()
	}
	if rerr := s.Store.SetWebhookResult(context.Background(), w.ID, errText, s.now()); rerr != nil && s.Log != nil {
		s.Log.Error("resultado del webhook", "webhook_id", w.ID, "err", rerr)
	}
	return err
}

// notifyEvent manda el aviso a los webhooks generales y, si userID no es nil, al
// webhook propio de ese usuario. No bloquea: corre en segundo plano.
func (s *Service) notifyEvent(ctx context.Context, m notify.Message, userID *int64) {
	if s.Sender == nil {
		return
	}
	targets, err := s.Store.ListWebhooks(ctx, nil)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("avisos", "err", err)
		}
		return
	}
	if userID != nil {
		if own, err := s.Store.ListWebhooks(ctx, userID); err == nil {
			targets = append(targets, own...)
		}
	}
	for _, w := range targets {
		s.notifyWG.Add(1)
		go func(w *store.Webhook) {
			defer s.notifyWG.Done()
			for i := 0; ; i++ {
				c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				err := s.deliverOnce(c, w, m)
				cancel()
				if err == nil || errors.Is(err, notify.ErrURL) || i >= len(notifyRetries) {
					if err != nil && s.Log != nil {
						s.Log.Warn("aviso no entregado", "webhook_id", w.ID, "event", m.Event, "err", err)
					}
					return
				}
				time.Sleep(notifyRetries[i])
			}
		}(w)
	}
}

// WaitNotifications espera los envíos en curso (pruebas y apagado del servidor).
func (s *Service) WaitNotifications() { s.notifyWG.Wait() }

// ---------- Inicio de sesión nuevo ----------

// checkNewLogin avisa si el usuario entra con un navegador o desde una red que no
// había usado, y recuerda los dos.
func (s *Service) checkNewLogin(ctx context.Context, op *store.Operator, ip, userAgent string) {
	browser, network := notify.Browser(userAgent), notify.Network(ip)
	bk, nk, seen, err := s.Store.LoginKnown(ctx, op.ID, browser, network)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("origen del inicio de sesión", "err", err)
		}
		return
	}
	if err := s.Store.RememberLogin(ctx, op.ID, browser, network, s.now()); err != nil && s.Log != nil {
		s.Log.Error("recordar el inicio de sesión", "err", err)
	}
	if bk && nk {
		return
	}
	var why []string
	switch {
	case !seen:
		why = append(why, "primer inicio de sesión")
	default:
		if !bk {
			why = append(why, "navegador nuevo")
		}
		if !nk {
			why = append(why, "red nueva")
		}
	}
	text := fmt.Sprintf("%s (%s) entró a la consola desde %s con %s (%s).", op.Name(), op.Username, ip, browser, strings.Join(why, ", "))
	s.notifyEvent(ctx, s.message(ctx, "login_new", "Inicio de sesión nuevo", text, map[string]any{
		"username": op.Username, "ip": ip, "browser": browser, "network": network,
		"new_browser": !bk, "new_network": !nk, "first_login": !seen,
	}), &op.ID)
}

// ---------- Eventos de la auditoría que generan aviso ----------

func metaStr(m map[string]any, k string) string {
	if v, ok := m[k].(string); ok {
		return v
	}
	if v, ok := m[k]; ok && v != nil {
		return fmt.Sprint(v)
	}
	return ""
}

var roleNames = map[string]string{store.RoleAdmin: "administrador", store.RoleTechnician: "técnico"}

// eventNotice dice si un evento de la auditoría genera aviso, y su título y texto.
func eventNotice(e store.AuditEvent) (title, text string, ok bool) {
	who := strings.TrimPrefix(e.Actor, "operator:")
	m := e.Meta
	switch e.Type {
	case "device_enrolled":
		return "Equipo inscrito", fmt.Sprintf("Se instaló en %s (usuario %s).", metaStr(m, "hostname"), metaStr(m, "win_user")), true
	case "device_revoked":
		return "Equipo revocado", fmt.Sprintf("%s revocó el acceso de %s.", who, metaStr(m, "hostname")), true
	case "client_deleted":
		return "PC eliminada", fmt.Sprintf("%s eliminó la PC «%s».", who, metaStr(m, "name")), true
	case "user_created":
		return "Usuario nuevo", fmt.Sprintf("%s dio de alta a %s (%s).", who, metaStr(m, "username"), roleNames[metaStr(m, "role")]), true
	case "user_updated":
		return "Usuario modificado", fmt.Sprintf("%s modificó a %s (rol: %s).", who, metaStr(m, "username"), roleNames[metaStr(m, "role")]), true
	case "user_disabled":
		return "Usuario desactivado", fmt.Sprintf("%s desactivó a %s.", who, metaStr(m, "username")), true
	case "user_enabled":
		return "Usuario reactivado", fmt.Sprintf("%s reactivó a %s.", who, metaStr(m, "username")), true
	case "user_reset":
		return "Acceso restablecido", fmt.Sprintf("%s restableció el acceso de %s (contraseña temporal nueva).", who, metaStr(m, "username")), true
	}
	return "", "", false
}
