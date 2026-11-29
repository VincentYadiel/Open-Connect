package httpapi

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"strings"

	"soporte/server/web"
)

// Huella de contenido de /static: las páginas enlazan "/static/<archivo>?v=<huella>".
// Si el archivo cambia, cambia su dirección, así que ningún caché (el navegador o
// Cloudflare, que fija su propio max-age) puede servir una versión vieja después de
// actualizar. Con la huella vigente, el archivo se cachea un año.
var assetVersions = func() map[string]string {
	m := map[string]string{}
	err := fs.WalkDir(web.FS, "static", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(web.FS, p)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(b)
		m[strings.TrimPrefix(p, "static/")] = hex.EncodeToString(sum[:6])
		return nil
	})
	if err != nil {
		panic(err)
	}
	return m
}()

// assetURL devuelve la dirección con huella de un archivo de static/ (para las
// plantillas: {{asset "console.css"}}). Un nombre que no existe es un error de
// programación: la plantilla falla y las pruebas lo detectan.
func assetURL(name string) (string, error) {
	v, ok := assetVersions[name]
	if !ok {
		return "", &missingAssetError{name}
	}
	return "/static/" + name + "?v=" + v, nil
}

type missingAssetError struct{ name string }

func (e *missingAssetError) Error() string { return "static/" + e.name + " no existe" }
