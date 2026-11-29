// Package web contiene las páginas y archivos estáticos embebidos en el binario.
package web

import "embed"

// FS contiene templates/ y static/.
//
//go:embed templates static
var FS embed.FS
