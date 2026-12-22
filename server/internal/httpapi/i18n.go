package httpapi

import (
	"html/template"
	"io/fs"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"soporte/server/internal/i18n"
	"soporte/server/web"
)

// Idiomas de la consola y de la página de ayuda: español (el texto de origen, en el
// código) e inglés. El diccionario es uno solo, static/i18n-en.js: texto en español →
// texto en inglés. Lo usa la consola en el navegador (t() de i18n.js) y el servidor
// para las plantillas. Lo que no está en el diccionario queda en español.
//
// El idioma sale de la cookie oc_lang (la consola la cambia desde Mi cuenta) o, si no
// hay, del idioma del navegador (Accept-Language). Si el navegador no pide ni español
// ni inglés, va inglés; sin Accept-Language, español.
const (
	langES     = i18n.ES
	langEN     = i18n.EN
	langCookie = "oc_lang"
)

var enDict = i18n.Dict()

func langOf(r *http.Request) string {
	if c, err := r.Cookie(langCookie); err == nil && (c.Value == langES || c.Value == langEN) {
		return c.Value
	}
	return langFromAccept(r.Header.Get("Accept-Language"))
}

// pickLang es el idioma de una página: ?lang= en la dirección (el enlace «English» /
// «Español», que queda guardado en la cookie) o langOf.
func (s *Server) pickLang(w http.ResponseWriter, r *http.Request) string {
	if l := r.URL.Query().Get("lang"); l == langES || l == langEN {
		http.SetCookie(w, &http.Cookie{Name: langCookie, Value: l, Path: "/", MaxAge: 365 * 24 * 3600,
			Secure: s.cfg.Scheme == "https", SameSite: http.SameSiteLaxMode})
		return l
	}
	return langOf(r)
}

// langSwitch es el enlace al otro idioma (misma página, sin el mensaje de error).
type langSwitch struct{ Href, Text, Lang string }

func switchOf(r *http.Request, lang string) langSwitch {
	q := r.URL.Query()
	q.Del("e")
	sw := langSwitch{Text: "English", Lang: langEN}
	if lang == langEN {
		sw = langSwitch{Text: "Español", Lang: langES}
	}
	q.Set("lang", sw.Lang)
	sw.Href = "?" + q.Encode()
	return sw
}

// langFromAccept elige entre español e inglés según Accept-Language (con sus pesos q).
// Sin encabezado (curl, otros programas), español, el idioma de origen.
func langFromAccept(h string) string {
	if strings.TrimSpace(h) == "" {
		return langES
	}
	best, bestQ := langEN, -1.0
	for _, part := range strings.Split(h, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		base, _, _ := strings.Cut(strings.ToLower(strings.TrimSpace(tag)), "-")
		if (base == langES || base == langEN) && q > 0 && q > bestQ {
			best, bestQ = base, q
		}
	}
	return best
}

// tr traduce un texto exacto (sin cambios en español o si no está en el diccionario).
func tr(lang, s string) string { return i18n.T(lang, s) }

var (
	tmplTagRe  = regexp.MustCompile(`(?s)<script\b.*?</script>|<style\b.*?</style>|<!--.*?-->|<[^>]*>`)
	tmplAttrRe = regexp.MustCompile(`\b(placeholder|title|aria-label|alt|data-msg)="([^"]*)"`)
	htmlKeyRe  = regexp.MustCompile(`<[a-z/][^>]*>`)
)

// translateTemplate pasa el código de una plantilla al inglés: primero las frases con
// etiquetas adentro (claves del diccionario con «<», enteras), después cada texto entre
// etiquetas y los atributos que se leen (placeholder, title, aria-label, alt, data-msg).
func translateTemplate(src string) string {
	var html []string
	for k := range enDict {
		if htmlKeyRe.MatchString(k) {
			html = append(html, k)
		}
	}
	sort.Slice(html, func(i, j int) bool { return len(html[i]) > len(html[j]) })
	for _, k := range html {
		src = strings.ReplaceAll(src, k, enDict[k])
	}
	src = strings.Replace(src, `<html lang="es">`, `<html lang="en">`, 1)
	var out strings.Builder
	last := 0
	text := func(s string) {
		trim := strings.TrimSpace(s)
		if v, ok := enDict[trim]; ok && trim != "" {
			i := strings.Index(s, trim)
			s = s[:i] + template.HTMLEscapeString(v) + s[i+len(trim):]
		}
		out.WriteString(s)
	}
	for _, m := range tmplTagRe.FindAllStringIndex(src, -1) {
		text(src[last:m[0]])
		tag := src[m[0]:m[1]]
		if !strings.HasPrefix(tag, "<script") && !strings.HasPrefix(tag, "<style") && !strings.HasPrefix(tag, "<!--") {
			tag = tmplAttrRe.ReplaceAllStringFunc(tag, func(a string) string {
				p := tmplAttrRe.FindStringSubmatch(a)
				if v, ok := enDict[p[2]]; ok {
					return p[1] + `="` + template.HTMLEscapeString(v) + `"`
				}
				return a
			})
		}
		out.WriteString(tag)
		last = m[1]
	}
	text(src[last:])
	return out.String()
}

// pageTemplates: cada plantilla en los dos idiomas.
type pageTemplates map[string]*template.Template

func parsePage(name string) pageTemplates {
	b, err := fs.ReadFile(web.FS, "templates/"+name)
	if err != nil {
		panic(err)
	}
	return pageTemplates{
		langES: template.Must(template.New(name).Funcs(tmplFuncs).Parse(string(b))),
		langEN: template.Must(template.New(name).Funcs(tmplFuncs).Parse(translateTemplate(string(b)))),
	}
}

// render ejecuta la plantilla en el idioma del pedido.
func (p pageTemplates) render(w http.ResponseWriter, r *http.Request, lang string, data any) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Add("Vary", "Accept-Language, Cookie")
	_ = p[lang].Execute(w, data)
}
