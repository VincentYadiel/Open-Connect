package app

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/i18n"
	"soporte/server/internal/notify"
	"soporte/server/internal/store"
)

// Avisos por webhook: los generales (los configura un administrador) reciben todos;
// el webhook propio de cada usuario recibe sus inicios de sesión nuevos. Se mandan en
// segundo plano con reintentos; el resultado queda en el webhook (sin la URL). Cada
// webhook tiene su idioma (es o en): el aviso se arma en ese idioma.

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

func checkLang(lang string) (string, error) {
	if lang == "" {
		return i18n.ES, nil
	}
	if !i18n.Valid(lang) {
		return "", Invalid("idioma inválido (es o en)")
	}
	return lang, nil
}

// AddWebhook agrega un webhook general.
func (s *Service) AddWebhook(ctx context.Context, actor *store.Operator, name, kind, rawURL, lang, ip string) (*store.Webhook, error) {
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
	lang, err := checkLang(lang)
	if err != nil {
		return nil, err
	}
	enc, hint, err := s.sealURL(rawURL)
	if err != nil {
		return nil, err
	}
	w, err := s.Store.AddWebhook(ctx, name, kind, lang, enc, hint, s.now())
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_added", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"name": name, "kind": kind, "url": hint, "lang": lang}})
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
func (s *Service) SetMyWebhook(ctx context.Context, op *store.Operator, kind, rawURL, lang, ip string) (*store.Webhook, error) {
	if !notify.ValidKind(kind) {
		return nil, Invalid("tipo de webhook inválido")
	}
	lang, err := checkLang(lang)
	if err != nil {
		return nil, err
	}
	enc, hint, err := s.sealURL(rawURL)
	if err != nil {
		return nil, err
	}
	w, err := s.Store.SetUserWebhook(ctx, op.ID, kind, lang, enc, hint, s.now())
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_added", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"name": "propio", "kind": kind, "url": hint, "lang": lang}})
	return w, nil
}

// SetWebhookLang cambia el idioma de los avisos de un webhook: el propio de actor
// (mine) o el general id (solo administradores).
func (s *Service) SetWebhookLang(ctx context.Context, actor *store.Operator, id int64, mine bool, lang, ip string) (*store.Webhook, error) {
	if !i18n.Valid(lang) {
		return nil, Invalid("idioma inválido (es o en)")
	}
	var owner *int64
	if mine {
		owner = &actor.ID
	} else if !actor.IsAdmin() {
		return nil, ErrForbidden
	}
	w, err := s.Store.SetWebhookLang(ctx, id, owner, lang)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrWebhookNotFound
	}
	if err != nil {
		return nil, err
	}
	name := w.Name
	if mine {
		name = "propio"
	}
	s.audit(ctx, store.AuditEvent{Type: "webhook_updated", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"name": name, "lang": lang}})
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
	n := notice{event: "test", text: func(lang string) (string, string) {
		if lang == i18n.EN {
			return "Test alert", fmt.Sprintf("%s tested this webhook from the console.", actor.Name())
		}
		return "Aviso de prueba", fmt.Sprintf("%s probó este webhook desde la consola.", actor.Name())
	}}
	if err := s.deliverOnce(ctx, w, s.message(ctx, n, w.Lang)); err != nil {
		return Invalid("el webhook no respondió bien: " + err.Error())
	}
	return nil
}

// notice es un aviso por armar: el título y el texto salen en el idioma de cada webhook.
type notice struct {
	event string
	data  map[string]any
	text  func(lang string) (title, text string)
}

// message arma el aviso en un idioma, con el nombre de la marca.
func (s *Service) message(ctx context.Context, n notice, lang string) notify.Message {
	title, text := n.text(lang)
	return notify.Message{Event: n.event, Product: s.Brand(ctx).ProductName(), Title: title, Text: text, At: s.now(), Data: n.data}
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
func (s *Service) notifyEvent(ctx context.Context, n notice, userID *int64) {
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
	msgs := map[string]notify.Message{}
	for _, w := range targets {
		m, ok := msgs[w.Lang]
		if !ok {
			m = s.message(ctx, n, w.Lang)
			msgs[w.Lang] = m
		}
		s.notifyWG.Add(1)
		go func(w *store.Webhook, m notify.Message) {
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
		}(w, m)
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
	text := func(lang string) (string, string) {
		var why []string
		switch {
		case !seen:
			why = append(why, pick(lang, "primer inicio de sesión", "first sign-in"))
		default:
			if !bk {
				why = append(why, pick(lang, "navegador nuevo", "new browser"))
			}
			if !nk {
				why = append(why, pick(lang, "red nueva", "new network"))
			}
		}
		if lang == i18n.EN {
			return "New sign-in", fmt.Sprintf("%s (%s) signed in to the console from %s with %s (%s).",
				op.Name(), op.Username, ip, browserEN(browser), strings.Join(why, ", "))
		}
		return "Inicio de sesión nuevo", fmt.Sprintf("%s (%s) entró a la consola desde %s con %s (%s).",
			op.Name(), op.Username, ip, browser, strings.Join(why, ", "))
	}
	s.notifyEvent(ctx, notice{event: "login_new", text: text, data: map[string]any{
		"username": op.Username, "ip": ip, "browser": browser, "network": network,
		"new_browser": !bk, "new_network": !nk, "first_login": !seen,
	}}, &op.ID)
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

func pick(lang, es, en string) string {
	if lang == i18n.EN {
		return en
	}
	return es
}

// browserEN pasa al inglés el resumen de notify.Browser («Chrome en Windows»).
func browserEN(b string) string {
	b = strings.Replace(b, "Otro navegador", "Other browser", 1)
	b = strings.Replace(b, "otro sistema", "other system", 1)
	return strings.Replace(b, " en ", " on ", 1)
}

var roleNames = map[string]map[string]string{
	i18n.ES: {store.RoleAdmin: "administrador", store.RoleTechnician: "técnico"},
	i18n.EN: {store.RoleAdmin: "administrator", store.RoleTechnician: "technician"},
}

// eventNotice dice si un evento de la auditoría genera aviso y, en cada idioma, su
// título y texto.
func eventNotice(e store.AuditEvent) (func(lang string) (string, string), bool) {
	who := strings.TrimPrefix(e.Actor, "operator:")
	m := e.Meta
	str := func(k string) string { return metaStr(m, k) }
	type pair struct{ title, text string }
	var es, en pair
	switch e.Type {
	case "device_enrolled":
		es = pair{"Equipo inscrito", fmt.Sprintf("Se instaló en %s (usuario %s).", str("hostname"), str("win_user"))}
		en = pair{"Computer enrolled", fmt.Sprintf("Installed on %s (user %s).", str("hostname"), str("win_user"))}
	case "device_revoked":
		es = pair{"Equipo revocado", fmt.Sprintf("%s revocó el acceso de %s.", who, str("hostname"))}
		en = pair{"Computer revoked", fmt.Sprintf("%s revoked access for %s.", who, str("hostname"))}
	case "client_deleted":
		es = pair{"PC eliminada", fmt.Sprintf("%s eliminó la PC «%s».", who, str("name"))}
		en = pair{"PC deleted", fmt.Sprintf("%s deleted the PC “%s”.", who, str("name"))}
	case "user_created":
		es = pair{"Usuario nuevo", fmt.Sprintf("%s dio de alta a %s (%s).", who, str("username"), roleNames[i18n.ES][str("role")])}
		en = pair{"New user", fmt.Sprintf("%s created %s (%s).", who, str("username"), roleNames[i18n.EN][str("role")])}
	case "user_updated":
		es = pair{"Usuario modificado", fmt.Sprintf("%s modificó a %s (rol: %s).", who, str("username"), roleNames[i18n.ES][str("role")])}
		en = pair{"User changed", fmt.Sprintf("%s changed %s (role: %s).", who, str("username"), roleNames[i18n.EN][str("role")])}
	case "user_disabled":
		es = pair{"Usuario desactivado", fmt.Sprintf("%s desactivó a %s.", who, str("username"))}
		en = pair{"User deactivated", fmt.Sprintf("%s deactivated %s.", who, str("username"))}
	case "user_enabled":
		es = pair{"Usuario reactivado", fmt.Sprintf("%s reactivó a %s.", who, str("username"))}
		en = pair{"User reactivated", fmt.Sprintf("%s reactivated %s.", who, str("username"))}
	case "backup_failed":
		auto := m["automatic"] == true
		es = pair{"Respaldo fallido", fmt.Sprintf("El respaldo %s falló: %s", map[bool]string{true: "automático", false: "manual"}[auto], str("error"))}
		en = pair{"Backup failed", fmt.Sprintf("The %s backup failed: %s", map[bool]string{true: "automatic", false: "manual"}[auto], i18n.Message(i18n.EN, str("error")))}
	case "backup_restored":
		es = pair{"Respaldo restaurado", fmt.Sprintf("%s restauró un respaldo del %s.", who, str("created"))}
		en = pair{"Backup restored", fmt.Sprintf("%s restored a backup from %s.", who, str("created"))}
	case "user_reset":
		es = pair{"Acceso restablecido", fmt.Sprintf("%s restableció el acceso de %s (contraseña temporal nueva).", who, str("username"))}
		en = pair{"Access reset", fmt.Sprintf("%s reset access for %s (new temporary password).", who, str("username"))}
	default:
		return nil, false
	}
	return func(lang string) (string, string) {
		if lang == i18n.EN {
			return en.title, en.text
		}
		return es.title, es.text
	}, true
}
