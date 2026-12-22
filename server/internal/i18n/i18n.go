// Package i18n es el diccionario español → inglés de Open Connect: el texto de origen
// está en español en el código y la traducción, en server/web/static/i18n-en.js (el
// mismo archivo que usa la consola en el navegador). Lo usan las plantillas, y los
// avisos por webhook en inglés.
package i18n

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"regexp"
	"sort"
	"strings"

	"soporte/server/web"
)

const (
	ES = "es"
	EN = "en"
)

// Valid dice si lang es un idioma conocido.
func Valid(lang string) bool { return lang == ES || lang == EN }

var dict = load()

// load lee el objeto JSON de i18n-en.js (lo que sigue a «window.OC_EN = »).
func load() map[string]string {
	b, err := fs.ReadFile(web.FS, "static/i18n-en.js")
	if err != nil {
		panic(err)
	}
	i, j := bytes.Index(b, []byte("window.OC_EN = {")), bytes.LastIndexByte(b, '}')
	if i < 0 || j < i {
		panic("i18n-en.js: sin «window.OC_EN = {»")
	}
	i += len("window.OC_EN = ")
	m := map[string]string{}
	if err := json.Unmarshal(b[i:j+1], &m); err != nil {
		panic("i18n-en.js: " + err.Error())
	}
	return m
}

// Dict es el diccionario entero (no modificarlo).
func Dict() map[string]string { return dict }

// T traduce un texto exacto (sin cambios en español o si no está en el diccionario).
func T(lang, s string) string {
	if lang == EN {
		if v, ok := dict[s]; ok {
			return v
		}
	}
	return s
}

type pattern struct {
	re    *regexp.Regexp
	order []int
	en    string
}

var (
	placeholder = regexp.MustCompile(`\{(\d+)\}`)
	patterns    = buildPatterns()
)

// Claves con {n} como expresiones regulares, de la más específica a la más general;
// las que son casi solo datos («{0} de {1}») no sirven para mensajes.
func buildPatterns() []pattern {
	literal := func(k string) int { return len(placeholder.ReplaceAllString(k, "")) }
	var keys []string
	for k := range dict {
		if placeholder.MatchString(k) && literal(k) >= 12 {
			keys = append(keys, k)
		}
	}
	sort.Slice(keys, func(i, j int) bool {
		if a, b := literal(keys[i]), literal(keys[j]); a != b {
			return a > b
		}
		return keys[i] < keys[j]
	})
	out := make([]pattern, 0, len(keys))
	for _, k := range keys {
		var re strings.Builder
		var order []int
		re.WriteString(`(?s)^`)
		last := 0
		for _, m := range placeholder.FindAllStringSubmatchIndex(k, -1) {
			re.WriteString(regexp.QuoteMeta(k[last:m[0]]))
			re.WriteString(`(.+?)`)
			n := 0
			for _, c := range k[m[2]:m[3]] {
				n = n*10 + int(c-'0')
			}
			order = append(order, n)
			last = m[1]
		}
		re.WriteString(regexp.QuoteMeta(k[last:]) + `$`)
		out = append(out, pattern{regexp.MustCompile(re.String()), order, dict[k]})
	}
	return out
}

// Message traduce un mensaje de error (como tServer en la consola): exacto, por partes
// («motivo: detalle», cada una por separado) o con datos adentro (claves con {n}).
func Message(lang, msg string) string {
	if lang != EN || msg == "" {
		return msg
	}
	if v, ok := dict[msg]; ok {
		return v
	}
	if head, tail, ok := strings.Cut(msg, ": "); ok {
		if v, ok := dict[head]; ok {
			return v + ": " + Message(lang, tail)
		}
	}
	for _, p := range patterns {
		m := p.re.FindStringSubmatch(msg)
		if m == nil {
			continue
		}
		args := map[int]string{}
		for j, n := range p.order {
			args[n] = Message(lang, m[j+1])
		}
		return placeholder.ReplaceAllStringFunc(p.en, func(s string) string {
			n := 0
			for _, c := range s[1 : len(s)-1] {
				n = n*10 + int(c-'0')
			}
			if v, ok := args[n]; ok {
				return v
			}
			return s
		})
	}
	return msg
}
