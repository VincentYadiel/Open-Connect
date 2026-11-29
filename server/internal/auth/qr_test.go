package auth

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"
)

func TestQRDataURL(t *testing.T) {
	_, uri, err := NewTOTP("Soporte Acme", "ana")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(uri, "issuer=Soporte%20Acme") {
		t.Fatalf("emisor: %s", uri)
	}
	d, err := QRDataURL(uri)
	if err != nil || !strings.HasPrefix(d, "data:image/png;base64,") {
		t.Fatalf("%v %.40s", err, d)
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(d, "data:image/png;base64,"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(raw))
	if err != nil || got.Bounds() != image.Rect(0, 0, 240, 240) {
		t.Fatalf("png: %v %v", err, got.Bounds())
	}
	// El QR codifica exactamente el URI: se compara con uno armado aparte.
	code, _ := qr.Encode(uri, qr.M, qr.Auto)
	want, _ := barcode.Scale(code, 240, 240)
	for y := 0; y < 240; y += 3 {
		for x := 0; x < 240; x += 3 {
			r1, _, _, _ := got.At(x, y).RGBA()
			r2, _, _, _ := want.At(x, y).RGBA()
			if (r1 > 0x8000) != (r2 > 0x8000) {
				t.Fatalf("píxel distinto en %d,%d", x, y)
			}
		}
	}
	if _, err := QRDataURL("no es un uri"); err == nil {
		t.Fatal("aceptó un URI inválido")
	}
}
