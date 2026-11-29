package brand

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"os"
	"strings"
	"testing"
)

func TestNamesAndDefaults(t *testing.T) {
	var b Brand
	if b.ProductName() != "Open Connect" || b.Custom() || b.CreditVisible() || b.Initials() != "OC" || b.ExeName() != "OpenConnect.exe" {
		t.Fatalf("por defecto: %q %v %v %q %q", b.ProductName(), b.Custom(), b.CreditVisible(), b.Initials(), b.ExeName())
	}
	if b.HelpTitleText() != DefaultHelpTitle || b.HelpIntroText() != DefaultHelpIntro || b.HelpFooterText() != DefaultHelpFooter {
		t.Fatal("textos por defecto")
	}
	for name, want := range map[string][2]string{
		"Soporte Acme":            {"SoporteAcme.exe", "SA"},
		"Técnica Ñandú & Cía.":    {"TecnicaNanduCia.exe", "TÑ"},
		"mi soporte 24/7":         {"MiSoporte247.exe", "MS"},
		"日本 サポート":                 {"OpenConnect.exe", "日サ"},
		"x":                       {"X.exe", "X"},
		strings.Repeat("ab ", 30): {strings.Repeat("Ab", 20) + ".exe", "AA"},
	} {
		b := Brand{Settings: Settings{Name: name}}
		if b.ExeName() != want[0] || b.Initials() != want[1] {
			t.Errorf("%q: %q %q", name, b.ExeName(), b.Initials())
		}
	}
	// El crédito aparece con marca propia y se puede quitar.
	b = Brand{Settings: Settings{Name: "Soporte Acme"}}
	if !b.Custom() || !b.CreditVisible() {
		t.Fatal("crédito con marca propia")
	}
	b.HideCredit = true
	if b.CreditVisible() {
		t.Fatal("crédito oculto")
	}
	if !(Brand{LogoSHA: "x"}).Custom() {
		t.Fatal("un logo ya es marca propia")
	}
}

func TestValidate(t *testing.T) {
	ok := Settings{Name: "Soporte Acme", Color: "#2c5cc5", BgColor: "#ffffff", HelpTitle: "Hola", HelpIntro: "Escribe el código", HelpFooter: "Acme S.A."}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Settings{}).Validate(); err != nil {
		t.Fatalf("vacío = por defecto: %v", err)
	}
	bad := []Settings{
		{Name: strings.Repeat("a", MaxName+1)},
		{Name: "<script>"},
		{Name: "a\x00b"},
		{Name: " espacios "},
		{HelpTitle: strings.Repeat("a", MaxHelpTitle+1)},
		{HelpIntro: strings.Repeat("a", MaxHelpIntro+1)},
		{HelpFooter: "línea\nnueva"},
		{Color: "red"},
		{Color: "#12345"},
		{Color: "#ffff00"}, // muy claro para texto blanco
		{BgColor: "#gggggg"},
	}
	for _, s := range bad {
		if s.Validate() == nil {
			t.Errorf("aceptó %+v", s)
		}
	}
	s := Settings{Name: "  Acme ", Color: " #2C5CC5 "}
	s.Normalize()
	if s.Name != "Acme" || s.Color != "#2c5cc5" {
		t.Fatalf("%+v", s)
	}
	if c := ContrastWithWhite(0, 0, 0); c < 20 || c > 21.1 {
		t.Fatalf("contraste negro: %v", c)
	}
}

func TestCSS(t *testing.T) {
	if (Brand{}).CSS() != "" {
		t.Fatal("sin marca no hay reglas")
	}
	css := Brand{Settings: Settings{Color: "#2c5cc5", BgColor: "#f0f0f0"}, BackgroundSHA: "abc"}.CSS()
	for _, want := range []string{"--blue: #2c5cc5", "--blue-dark: #", "--blue-soft: #", "background-color: #f0f0f0", `url("/brand/background?v=abc")`} {
		if !strings.Contains(css, want) {
			t.Errorf("falta %q en %s", want, css)
		}
	}
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func solid(w, h int, c color.Color) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	return img
}

// hugePNG: un PNG chico en bytes que declara w×h píxeles (IHDR con CRC correcto).
func hugePNG(t *testing.T, w, h uint32) []byte {
	data := encodePNG(t, solid(1, 1, color.Black))
	ihdr := data[8+8 : 8+8+13]
	binary.BigEndian.PutUint32(ihdr[0:], w)
	binary.BigEndian.PutUint32(ihdr[4:], h)
	binary.BigEndian.PutUint32(data[8+8+13:], crc32.ChecksumIEEE(data[8+4:8+8+13]))
	return data
}

func TestImages(t *testing.T) {
	// Logo grande: queda en 512 de lado, PNG.
	out, img, err := Logo(encodePNG(t, solid(1200, 600, color.NRGBA{200, 0, 0, 255})))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 512 || img.Bounds().Dy() != 256 {
		t.Fatalf("logo: %v", img.Bounds())
	}
	if _, f, err := image.DecodeConfig(bytes.NewReader(out)); err != nil || f != "png" {
		t.Fatalf("logo no es PNG: %v %s", err, f)
	}
	// Logo chico: no se agranda. JPG también vale.
	var jb bytes.Buffer
	_ = jpeg.Encode(&jb, solid(64, 64, color.White), nil)
	if _, img, err := Logo(jb.Bytes()); err != nil || img.Bounds().Dx() != 64 {
		t.Fatalf("jpg: %v", err)
	}

	// WebP también vale (solo se decodifica: sale como PNG).
	wb, err := os.ReadFile("testdata/sample.webp")
	if err != nil {
		t.Fatal(err)
	}
	if out, img, err := Logo(wb); err != nil || img.Bounds().Dx() == 0 {
		t.Fatalf("webp: %v", err)
	} else if _, f, _ := image.DecodeConfig(bytes.NewReader(out)); f != "png" {
		t.Fatalf("webp no sale como PNG: %s", f)
	}
	if _, err := Background(wb); err != nil {
		t.Fatalf("webp de fondo: %v", err)
	}

	// Rechazos: GIF, basura, vacío, dimensiones enormes.
	var gb bytes.Buffer
	_ = gif.Encode(&gb, solid(8, 8, color.Black), nil)
	for name, data := range map[string][]byte{
		"gif": gb.Bytes(), "basura": []byte("<svg onload=alert(1)>"), "vacío": nil,
		"enorme": hugePNG(t, 100000, 100000), "muchos píxeles": hugePNG(t, 7999, 7999),
		"grande en bytes": make([]byte, MaxUploadBytes+1),
	} {
		if _, _, err := Logo(data); !errors.Is(err, ErrImage) {
			t.Errorf("%s: %v", name, err)
		}
	}

	// Fondo: JPG de hasta 2560.
	bg, err := Background(encodePNG(t, solid(3000, 1000, color.NRGBA{0, 0, 200, 128})))
	if err != nil {
		t.Fatal(err)
	}
	cfg, f, err := image.DecodeConfig(bytes.NewReader(bg))
	if err != nil || f != "jpeg" || cfg.Width != 2560 {
		t.Fatalf("fondo: %v %s %d", err, f, cfg.Width)
	}

	// Ícono: encabezado ICO con 5 tamaños, cada uno PNG cuadrado.
	ico, err := ICO(img)
	if err != nil {
		t.Fatal(err)
	}
	if binary.LittleEndian.Uint16(ico[2:]) != 1 || binary.LittleEndian.Uint16(ico[4:]) != uint16(len(iconSizes)) {
		t.Fatalf("encabezado: % x", ico[:6])
	}
	for i, n := range iconSizes {
		e := ico[6+16*i:]
		size, off := binary.LittleEndian.Uint32(e[8:]), binary.LittleEndian.Uint32(e[12:])
		c, f, err := image.DecodeConfig(bytes.NewReader(ico[off : off+size]))
		if err != nil || f != "png" || c.Width != n || c.Height != n {
			t.Fatalf("tamaño %d: %v %s %dx%d", n, err, f, c.Width, c.Height)
		}
		if want := uint8(n % 256); e[0] != want {
			t.Fatalf("ancho en la entrada %d: %d", n, e[0])
		}
	}
}
