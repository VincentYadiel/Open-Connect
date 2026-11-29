// Package brand tiene la marca propia de una instalación: nombre del producto,
// colores, textos de la página de ayuda, crédito, y el procesamiento de las imágenes
// (logo, fondo e ícono del agente). No toca la base de datos.
package brand

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DefaultName es el nombre del producto sin marca propia.
const DefaultName = "Open Connect"

// Textos por defecto de la página de ayuda.
const (
	DefaultHelpTitle  = "Recibir ayuda"
	DefaultHelpIntro  = "Escribe el código de 6 dígitos que te dio el técnico."
	DefaultHelpFooter = "Conexión cifrada · Solo con tu permiso"
)

// Color principal por defecto (el de la interfaz).
const DefaultColor = "#2c5cc5"

// Límites de los textos (en caracteres).
const (
	MaxName       = 40
	MaxHelpTitle  = 60
	MaxHelpIntro  = 300
	MaxHelpFooter = 120
)

// Settings son los datos editables de la marca (se guardan como JSON). Los vacíos
// usan el valor por defecto.
type Settings struct {
	Name       string `json:"name"`
	Color      string `json:"color"`    // #rrggbb
	BgColor    string `json:"bg_color"` // fondo de la página de ayuda, #rrggbb
	HelpTitle  string `json:"help_title"`
	HelpIntro  string `json:"help_intro"`
	HelpFooter string `json:"help_footer"`
	// HideCredit quita «con tecnología de Open Connect» (visible por defecto).
	HideCredit bool `json:"hide_credit"`
}

// Brand es la marca vigente: los datos editables más el hash de cada imagen (vacío
// si no hay). El hash sirve de versión en las URLs y para que el agente sepa si
// tiene que bajar el ícono.
type Brand struct {
	Settings
	LogoSHA       string `json:"logo_sha256,omitempty"`
	BackgroundSHA string `json:"background_sha256,omitempty"`
	IconSHA       string `json:"icon_sha256,omitempty"`
}

func or(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// ProductName es el nombre que ven técnicos y clientes.
func (b Brand) ProductName() string { return or(b.Name, DefaultName) }

// Custom indica si hay marca propia (otro nombre o un logo).
func (b Brand) Custom() bool { return b.ProductName() != DefaultName || b.LogoSHA != "" }

// CreditVisible indica si se muestra «con tecnología de Open Connect».
func (b Brand) CreditVisible() bool { return b.Custom() && !b.HideCredit }

// HelpTitleText, HelpIntroText y HelpFooterText devuelven los textos con sus valores por defecto.
func (b Brand) HelpTitleText() string  { return or(b.HelpTitle, DefaultHelpTitle) }
func (b Brand) HelpIntroText() string  { return or(b.HelpIntro, DefaultHelpIntro) }
func (b Brand) HelpFooterText() string { return or(b.HelpFooter, DefaultHelpFooter) }

// Initials son las iniciales del nombre para el cuadrito cuando no hay logo
// («Open Connect» → «OC», «Soporte Acme» → «SA»).
func (b Brand) Initials() string {
	var out []rune
	for _, w := range strings.Fields(b.ProductName()) {
		r, _ := utf8.DecodeRuneInString(w)
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, unicode.ToUpper(r))
		}
		if len(out) == 2 {
			break
		}
	}
	if len(out) == 0 {
		return "OC"
	}
	return string(out)
}

// fold quita los acentos más comunes del español y otros idiomas latinos.
var fold = strings.NewReplacer(
	"á", "a", "à", "a", "ä", "a", "â", "a", "ã", "a", "Á", "A", "À", "A", "Ä", "A", "Â", "A", "Ã", "A",
	"é", "e", "è", "e", "ë", "e", "ê", "e", "É", "E", "È", "E", "Ë", "E", "Ê", "E",
	"í", "i", "ì", "i", "ï", "i", "î", "i", "Í", "I", "Ì", "I", "Ï", "I", "Î", "I",
	"ó", "o", "ò", "o", "ö", "o", "ô", "o", "õ", "o", "Ó", "O", "Ò", "O", "Ö", "O", "Ô", "O", "Õ", "O",
	"ú", "u", "ù", "u", "ü", "u", "û", "u", "Ú", "U", "Ù", "U", "Ü", "U", "Û", "U",
	"ñ", "n", "Ñ", "N", "ç", "c", "Ç", "C",
)

// ExeName es el nombre del programa que descarga el cliente: las palabras del
// nombre, sin acentos ni símbolos, pegadas («Soporte Acme» → «SoporteAcme.exe»).
func (b Brand) ExeName() string {
	var sb strings.Builder
	for _, w := range strings.Fields(fold.Replace(b.ProductName())) {
		first := true
		for _, r := range w {
			if r > unicode.MaxASCII || !(unicode.IsLetter(r) || unicode.IsDigit(r)) {
				continue
			}
			if first {
				r = unicode.ToUpper(r)
				first = false
			}
			sb.WriteRune(r)
		}
	}
	name := sb.String()
	if len(name) > 40 {
		name = name[:40]
	}
	if name == "" {
		name = "OpenConnect"
	}
	return name + ".exe"
}

// ---------- Validación ----------

// validText: UTF-8, sin caracteres de control ni < >, sin espacios al borde y con
// largo entre min y max caracteres.
func validText(s string, min, max int) bool {
	if !utf8.ValidString(s) || s != strings.TrimSpace(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < min || n > max {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) || r == '<' || r == '>' {
			return false
		}
	}
	return true
}

// ParseColor lee un color #rrggbb.
func ParseColor(c string) (r, g, b uint8, err error) {
	if len(c) != 7 || c[0] != '#' {
		return 0, 0, 0, errors.New("color inválido: usa el formato #rrggbb")
	}
	v, err := strconv.ParseUint(c[1:], 16, 32)
	if err != nil {
		return 0, 0, 0, errors.New("color inválido: usa el formato #rrggbb")
	}
	return uint8(v >> 16), uint8(v >> 8), uint8(v), nil
}

// luminance es la luminancia relativa (WCAG).
func luminance(r, g, b uint8) float64 {
	ch := func(v uint8) float64 {
		c := float64(v) / 255
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*ch(r) + 0.7152*ch(g) + 0.0722*ch(b)
}

// ContrastWithWhite es el contraste (WCAG) del color con texto blanco.
func ContrastWithWhite(r, g, b uint8) float64 { return 1.05 / (luminance(r, g, b) + 0.05) }

// MinContrast: los botones llevan texto blanco sobre el color principal.
const MinContrast = 3.0

// Normalize recorta espacios y pasa los colores a minúsculas.
func (s *Settings) Normalize() {
	s.Name = strings.TrimSpace(s.Name)
	s.Color = strings.ToLower(strings.TrimSpace(s.Color))
	s.BgColor = strings.ToLower(strings.TrimSpace(s.BgColor))
	s.HelpTitle = strings.TrimSpace(s.HelpTitle)
	s.HelpIntro = strings.TrimSpace(s.HelpIntro)
	s.HelpFooter = strings.TrimSpace(s.HelpFooter)
}

// Validate revisa los datos (ya normalizados).
func (s Settings) Validate() error {
	switch {
	case !validText(s.Name, 0, MaxName):
		return fmt.Errorf("el nombre admite hasta %d caracteres, sin < ni >", MaxName)
	case !validText(s.HelpTitle, 0, MaxHelpTitle):
		return fmt.Errorf("el título admite hasta %d caracteres, sin < ni >", MaxHelpTitle)
	case !validText(s.HelpIntro, 0, MaxHelpIntro):
		return fmt.Errorf("el texto de bienvenida admite hasta %d caracteres, sin < ni >", MaxHelpIntro)
	case !validText(s.HelpFooter, 0, MaxHelpFooter):
		return fmt.Errorf("el pie admite hasta %d caracteres, sin < ni >", MaxHelpFooter)
	}
	if s.Color != "" {
		r, g, b, err := ParseColor(s.Color)
		if err != nil {
			return err
		}
		if ContrastWithWhite(r, g, b) < MinContrast {
			return errors.New("el color principal es muy claro: el texto blanco de los botones no se leería; elige uno más oscuro")
		}
	}
	if s.BgColor != "" {
		if _, _, _, err := ParseColor(s.BgColor); err != nil {
			return errors.New("color de fondo inválido: usa el formato #rrggbb")
		}
	}
	return nil
}

// ---------- CSS ----------

func hex(r, g, b uint8) string { return fmt.Sprintf("#%02x%02x%02x", r, g, b) }

// mix mezcla el color con otro (t = cuánto del otro).
func mix(r, g, b, r2, g2, b2 uint8, t float64) string {
	m := func(a, z uint8) uint8 { return uint8(math.Round(float64(a)*(1-t) + float64(z)*t)) }
	return hex(m(r, r2), m(g, g2), m(b, b2))
}

// CSS genera las reglas de la marca (se sirve como /brand.css, después de las hojas
// base, para no usar estilos inline: la CSP no los permite).
func (b Brand) CSS() string {
	var sb strings.Builder
	if b.Color != "" {
		if r, g, bl, err := ParseColor(b.Color); err == nil {
			fmt.Fprintf(&sb, ":root { --blue: %s; --blue-dark: %s; --blue-soft: %s; }\n",
				hex(r, g, bl), mix(r, g, bl, 0, 0, 0, .18), mix(r, g, bl, 255, 255, 255, .88))
		}
	}
	if b.BgColor != "" {
		if r, g, bl, err := ParseColor(b.BgColor); err == nil {
			fmt.Fprintf(&sb, "body.public { background-color: %s; }\n", hex(r, g, bl))
		}
	}
	if b.BackgroundSHA != "" {
		fmt.Fprintf(&sb, "body.public { background-image: url(\"/brand/background?v=%s\"); background-size: cover; background-position: center; background-attachment: fixed; }\n",
			b.BackgroundSHA)
	}
	return sb.String()
}
