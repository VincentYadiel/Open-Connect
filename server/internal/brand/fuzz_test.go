package brand

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"
)

// FuzzImages: lo que sube un administrador como logo o fondo. Nunca pánico, y lo
// aceptado sale como PNG/JPG de tamaño acotado.
func FuzzImages(f *testing.F) {
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, image.NewGray(image.Rect(0, 0, 4, 4)), nil)
	f.Add(jb.Bytes())
	f.Add([]byte("\x89PNG\r\n\x1a\n"))
	f.Add([]byte("<svg onload=alert(1)>"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if png, im, err := Logo(data); err == nil {
			if b := im.Bounds(); b.Dx() > logoMaxSide || b.Dy() > logoMaxSide || len(png) == 0 {
				t.Fatalf("logo fuera de límites: %v", b)
			}
			if _, err := ICO(im); err != nil {
				t.Fatalf("ícono: %v", err)
			}
		}
		if out, err := Background(data); err == nil {
			cfg, format, err := image.DecodeConfig(bytes.NewReader(out))
			if err != nil || format != "jpeg" || cfg.Width > bgMaxSide || cfg.Height > bgMaxSide {
				t.Fatalf("fondo: %v %s %v", err, format, cfg)
			}
		}
	})
}

// FuzzSettings: los textos y colores de la marca (los manda el panel).
func FuzzSettings(f *testing.F) {
	f.Add("Soporte Acme", "#2c5cc5", "Hola", "<b>")
	f.Fuzz(func(t *testing.T, name, color, title, intro string) {
		s := Settings{Name: name, Color: color, HelpTitle: title, HelpIntro: intro}
		s.Normalize()
		if s.Validate() != nil {
			return
		}
		b := Brand{Settings: s}
		_ = b.CSS()
		exe := b.ExeName()
		for _, r := range exe {
			if !(r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '.') {
				t.Fatalf("nombre de .exe con %q: %q", r, exe)
			}
		}
	})
}
