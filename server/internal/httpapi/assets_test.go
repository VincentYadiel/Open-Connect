package httpapi

import (
	"regexp"
	"strings"
	"testing"
)

// Todos los enlaces a /static llevan la huella vigente; con ella el archivo se cachea
// un año, sin ella (o con una vieja) el navegador tiene que volver a preguntar.
func TestStaticAssetsAreVersioned(t *testing.T) {
	h := New(testConfig(), discard(), Deps{}).Handler()
	get := func(host, path string) (int, string, string) {
		w := record(h, newReq("GET", host, path))
		return w.Code, w.Body.String(), w.Header().Get("Cache-Control")
	}
	ref := regexp.MustCompile(`/static/[^"'#?\s]+(\?v=[0-9a-f]+)?`)
	for _, host := range []string{"ayuda.test", "consola.test"} {
		code, page, _ := get(host, "/")
		if code != 200 {
			t.Fatalf("%s: %d", host, code)
		}
		refs := ref.FindAllString(page, -1)
		if len(refs) == 0 {
			t.Fatalf("%s: sin enlaces a /static", host)
		}
		for _, u := range refs {
			name, v, ok := strings.Cut(strings.TrimPrefix(u, "/static/"), "?v=")
			if !ok || v != assetVersions[name] {
				t.Fatalf("%s: enlace sin la huella vigente: %s", host, u)
			}
			if code, _, cc := get(host, u); code != 200 || !strings.Contains(cc, "immutable") {
				t.Fatalf("%s %s: %d %q", host, u, code, cc)
			}
		}
	}
	// El sprite de íconos también llega con huella a JavaScript.
	if _, page, _ := get("consola.test", "/"); !strings.Contains(page, `data-icons="/static/icons.svg?v=`+assetVersions["icons.svg"]+`"`) {
		t.Fatal("falta data-icons con la huella del sprite")
	}
	for _, u := range []string{"/static/console.css", "/static/console.css?v=viejo"} {
		if code, _, cc := get("consola.test", u); code != 200 || cc != "no-cache" {
			t.Fatalf("%s: %d %q", u, code, cc)
		}
	}
	if _, err := assetURL("no-existe.js"); err == nil {
		t.Fatal("aceptó un archivo inexistente")
	}
}
