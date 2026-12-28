// Package macapp entrega la app de Mac con los datos de conexión adentro, sin romper su
// firma. La app viene en un .zip armado por agent/build-macos.sh; acá se copia tal cual
// (sin descomprimir), con otro nombre de carpeta y un archivo más.
//
// El archivo va en Contents/Resources/en.lproj/locversion.plist: es una ruta que la firma
// de código de Apple deja afuera del sello, así que la app sigue siendo válida (y lo
// seguiría siendo notarizada). El programa lo lee de ahí (agent/src/platform/mac).
package macapp

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
)

// DataPath es el archivo con los datos de conexión, dentro de la app.
const DataPath = "Contents/Resources/en.lproj/locversion.plist"

// ErrBadApp: el .zip no es la app de Mac.
var ErrBadApp = errors.New("el paquete de la app de Mac no es válido")

// FolderName es el nombre de la app que ve el usuario («Soporte Acme.app»).
func FolderName(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == ':' || r == '\\' || unicode.IsControl(r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(strings.TrimLeft(name, ". "))
	if name == "" {
		name = "Open Connect"
	}
	return name + ".app"
}

// Write escribe en w la app de src (un .zip con una sola carpeta .app) llamada name y con
// data adentro.
func Write(w io.Writer, src *zip.Reader, name string, data []byte) error {
	root := ""
	for _, f := range src.File {
		if top, _, ok := strings.Cut(f.Name, "/"); ok && strings.HasSuffix(top, ".app") {
			root = top + "/"
			break
		}
	}
	if root == "" {
		return ErrBadApp
	}
	dst := FolderName(name) + "/"
	zw := zip.NewWriter(w)
	exe := false
	for _, f := range src.File {
		rel, ok := strings.CutPrefix(f.Name, root)
		if !ok || rel == DataPath {
			continue // __MACOSX y similares
		}
		exe = exe || strings.HasPrefix(rel, "Contents/MacOS/") && f.Mode()&0o100 != 0
		h := f.FileHeader
		h.Name = dst + rel
		h.Flags |= 0x800 // nombre en UTF-8
		out, err := zw.CreateRaw(&h)
		if err != nil {
			return err
		}
		in, err := f.OpenRaw()
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			return err
		}
	}
	if !exe {
		return fmt.Errorf("%w: sin programa ejecutable", ErrBadApp)
	}
	h := &zip.FileHeader{Name: dst + DataPath, Method: zip.Deflate}
	h.SetMode(0o644)
	out, err := zw.CreateHeader(h)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		return err
	}
	return zw.Close()
}
