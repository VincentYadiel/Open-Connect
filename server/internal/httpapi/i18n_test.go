package httpapi

import (
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"soporte/server/web"
)

func TestLangFromAccept(t *testing.T) {
	for h, want := range map[string]string{
		"":                             langES,
		"es-US,es;q=0.9,en-US;q=0.8":   langES,
		"en-US,en;q=0.9,es;q=0.8":      langEN,
		"fr-FR,fr;q=0.9":               langEN,
		"fr-FR,es;q=0.5,en;q=0.3":      langES,
		"de,en;q=0.2,es;q=0.1":         langEN,
		"es;q=0":                       langEN,
		"pt-BR, es-MX;q=0.7, en;q=0.6": langES,
	} {
		if got := langFromAccept(h); got != want {
			t.Errorf("%q: %s, se esperaba %s", h, got, want)
		}
	}
}

var placeholderRe = regexp.MustCompile(`\{\d+\}`)

// El diccionario: los datos ({0}, {1}…) y las etiquetas de cada clave tienen que estar
// también en la traducción.
func TestDictionary(t *testing.T) {
	if len(enDict) < 500 {
		t.Fatalf("diccionario con %d entradas", len(enDict))
	}
	tags := regexp.MustCompile(`<[a-z/][^>]*>`)
	for k, v := range enDict {
		if v == "" && k != "se desinstaló " {
			t.Errorf("%q sin traducción", k)
		}
		if a, b := strings.Join(sorted(placeholderRe.FindAllString(k, -1)), ","), strings.Join(sorted(placeholderRe.FindAllString(v, -1)), ","); a != b {
			t.Errorf("%q: datos %s, la traducción tiene %s", k, a, b)
		}
		if a, b := strings.Join(sorted(tags.FindAllString(k, -1)), ""), strings.Join(sorted(tags.FindAllString(v, -1)), ""); a != b {
			t.Errorf("%q: etiquetas distintas en la traducción", k)
		}
		if strings.Count(k, "{{") != strings.Count(v, "{{") {
			t.Errorf("%q: acciones de plantilla distintas en la traducción", k)
		}
	}
}

func sorted(s []string) []string {
	for i := range s {
		for j := i + 1; j < len(s); j++ {
			if s[j] < s[i] {
				s[i], s[j] = s[j], s[i]
			}
		}
	}
	return s
}

// Todo t("…") de la consola está en el diccionario.
func TestConsoleStringsTranslated(t *testing.T) {
	re := regexp.MustCompile(`\bt\(\s*("(?:[^"\\]|\\.)*")`)
	for _, f := range []string{"static/console.js", "static/files.js"} {
		b, err := fs.ReadFile(web.FS, f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range re.FindAllStringSubmatch(string(b), -1) {
			k, err := strconv.Unquote(m[1])
			if err != nil {
				t.Fatalf("%s: %s: %v", f, m[1], err)
			}
			if _, ok := enDict[k]; !ok {
				t.Errorf("%s: falta en i18n-en.js: %q", f, k)
			}
		}
	}
}

// Ningún texto de las plantillas queda en español en la versión en inglés (salvo los
// que son iguales en los dos idiomas).
func TestTemplatesTranslated(t *testing.T) {
	same := map[string]bool{"PC": true, "Windows": true, "Alt + Tab": true, "Ctrl + Esc": true, "XXXX-XXXX-XXXX": true,
		"setup.sh": true, "secrets/setup_code": true, "000 000": true, "▾": true}
	text := regexp.MustCompile(`[A-Za-zÁÉÍÓÚáéíóúñ]{2}`)
	segments := func(src string) []string {
		var out []string
		last := 0
		for _, m := range tmplTagRe.FindAllStringIndex(src, -1) {
			out = append(out, strings.TrimSpace(src[last:m[0]]))
			for _, a := range tmplAttrRe.FindAllStringSubmatch(src[m[0]:m[1]], -1) {
				out = append(out, a[2])
			}
			last = m[1]
		}
		return append(out, strings.TrimSpace(src[last:]))
	}
	for _, name := range []string{"public.html", "android.html", "console.html"} {
		b, err := fs.ReadFile(web.FS, "templates/"+name)
		if err != nil {
			t.Fatal(err)
		}
		es := map[string]bool{}
		for _, s := range segments(string(b)) {
			es[s] = true
		}
		en := translateTemplate(string(b))
		if !strings.Contains(en, `<html lang="en">`) {
			t.Errorf("%s: sin lang=en", name)
		}
		for _, s := range segments(en) {
			plain := regexp.MustCompile(`\{\{[^}]*\}\}`).ReplaceAllString(s, "")
			if es[s] && text.MatchString(plain) && !same[s] {
				t.Errorf("%s: sin traducir: %q", name, s)
			}
		}
	}
}

func TestPagesLanguage(t *testing.T) {
	h := New(testConfig(), discard(), Deps{}).Handler()
	get := func(host, path, accept, cookie string) (string, *http.Response) {
		r := newReq("GET", host, path)
		if accept != "" {
			r.Header.Set("Accept-Language", accept)
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: langCookie, Value: cookie})
		}
		w := record(h, r)
		return w.Body.String(), w.Result()
	}
	body, _ := get("consola.test", "/", "en-US,en;q=0.9", "")
	if !strings.Contains(body, `<html lang="en">`) || !strings.Contains(body, ">Sign in<") || !strings.Contains(body, `href="?lang=es"`) {
		t.Fatal("consola en inglés")
	}
	body, _ = get("consola.test", "/", "en-US,en;q=0.9", "es")
	if !strings.Contains(body, `<html lang="es">`) || !strings.Contains(body, ">Entrar<") {
		t.Fatal("la cookie no manda")
	}
	body, _ = get("ayuda.test", "/?e=invalid", "en", "")
	if !strings.Contains(body, "The code is not valid") || !strings.Contains(body, "Get help") || !strings.Contains(body, "Run anyway") {
		t.Fatal("ayuda en inglés")
	}
	body, res := get("ayuda.test", "/?lang=en", "es", "")
	if !strings.Contains(body, "Download the program") {
		t.Fatal("?lang=en")
	}
	var set bool
	for _, c := range res.Cookies() {
		set = set || (c.Name == langCookie && c.Value == langEN)
	}
	if !set {
		t.Fatal("?lang=en no guarda la cookie")
	}
	body, _ = get("ayuda.test", "/?p=android", "en", "")
	if !strings.Contains(body, "Type the code the technician gave you") || !strings.Contains(body, `href="?lang=es&amp;p=android"`) {
		t.Fatal("ayuda de Android en inglés")
	}
}

// Los mensajes de error que puede ver la consola (errors.New y writeErr con texto fijo)
// están en el diccionario. Los internos (que no llegan a la consola) van en la lista.
func TestServerErrorsTranslated(t *testing.T) {
	internal := map[string]bool{
		"clave de Android inesperada": true, "app de Android: clave de firma nueva": true, "no se pudo generar un código libre": true,
		"colisión de código activo": true, "transición de estado inválida": true, "hash con formato inválido": true,
		"versión de argon2 no soportada": true, "parámetros argon2 inválidos": true, "sal inválida": true, "hash inválido": true,
		"la clave debe tener 32 bytes": true, "URI TOTP inválido": true, "clave de firma inválida": true, "versión inválida (x.y.z)": true,
		"manifiesto inválido": true, "el archivo no tiene overlay": true, "overlay con largo inválido": true,
		"overlay con JSON inválido": true, "overlay incompleto o de otra versión": true, "frame vacío": true,
	}
	esWord := regexp.MustCompile(`[áéíóúñ¿¡]|\b(el|la|los|las|no|de|que|un|una|se|del|con|para|ya|hay)\b`)
	call := regexp.MustCompile(`(?:errors\.New|writeErr\([^,]+,[^,]+,)\s*"((?:[^"\\]|\\.)*)"\s*([+)])`)
	for _, dir := range []string{".", "../app", "../backup", "../brand", "../store", "../terminal", "../codes", "../notify", "../auth"} {
		files, err := filepathGlob(dir + "/*.go")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.HasSuffix(f, "_test.go") {
				continue
			}
			src := readFile(t, f)
			for _, m := range call.FindAllStringSubmatch(src, -1) {
				k, err := strconv.Unquote(`"` + m[1] + `"`)
				if err != nil || !esWord.MatchString(k) || internal[k] {
					continue
				}
				if m[2] == "+" { // "texto: " + detalle, o "texto " + versión + "…"
					k = strings.TrimSuffix(strings.TrimSpace(k), ":")
				}
				if _, ok := enDict[k]; ok {
					continue
				}
				if hasPrefixKey(k) {
					continue
				}
				t.Errorf("%s: falta en i18n-en.js: %q", f, k)
			}
		}
	}
}

// hasPrefixKey: el mensaje empieza con una clave con datos («actualiza el agente a {0} …»).
func hasPrefixKey(k string) bool {
	for key := range enDict {
		if i := strings.Index(key, "{0}"); i > 0 && strings.HasPrefix(key, k) {
			return true
		}
	}
	return false
}

func filepathGlob(p string) ([]string, error) { return filepath.Glob(p) }

func readFile(t *testing.T, f string) string {
	t.Helper()
	b, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
