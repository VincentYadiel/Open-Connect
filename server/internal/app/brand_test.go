package app_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"

	"soporte/server/internal/app"
	"soporte/server/internal/brand"
	"soporte/server/internal/store"
)

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(0, 0, color.Black)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBrandSettings(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()

	if b := e.svc.Brand(ctx); b.ProductName() != "Open Connect" || b.Custom() {
		t.Fatalf("por defecto: %+v", b)
	}
	tech := &store.Operator{ID: e.op.ID, Username: "x", Role: store.RoleTechnician}
	if _, err := e.svc.UpdateBrand(ctx, tech, brand.Settings{Name: "Acme"}, ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatalf("técnico: %v", err)
	}
	var inv *app.InvalidError
	if _, err := e.svc.UpdateBrand(ctx, e.op, brand.Settings{Color: "#ffff00"}, ""); !errors.As(err, &inv) {
		t.Fatalf("color claro: %v", err)
	}
	b, err := e.svc.UpdateBrand(ctx, e.op, brand.Settings{Name: " Soporte Acme ", Color: "#1A7F37", HelpTitle: "Hola"}, "1.1.1.1")
	if err != nil {
		t.Fatal(err)
	}
	if b.ProductName() != "Soporte Acme" || b.Color != "#1a7f37" || b.HelpTitleText() != "Hola" || b.ExeName() != "SoporteAcme.exe" {
		t.Fatalf("%+v", b)
	}
	// La caché devuelve lo guardado; y otro Service (otra instancia) lo lee de la BD.
	if e.svc.Brand(ctx).ProductName() != "Soporte Acme" {
		t.Fatal("caché")
	}
	other := &app.Service{Store: e.store, Clock: e.clk, Cfg: e.svc.Cfg}
	if other.Brand(ctx).HelpTitle != "Hola" {
		t.Fatal("BD")
	}
	if !strings.Contains(strings.Join(e.aud.types(), ","), "brand_updated") {
		t.Fatal("auditoría")
	}
	// Volver a los valores por defecto.
	if b, _ := e.svc.UpdateBrand(ctx, e.op, brand.Settings{}, ""); b.Custom() {
		t.Fatalf("por defecto: %+v", b)
	}
}

func TestBrandImages(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	tech := &store.Operator{Role: store.RoleTechnician}
	if _, err := e.svc.SetBrandImage(ctx, tech, app.BrandLogo, pngOf(t, 10, 10), ""); !errors.Is(err, app.ErrForbidden) {
		t.Fatal(err)
	}
	var inv *app.InvalidError
	if _, err := e.svc.SetBrandImage(ctx, e.op, app.BrandLogo, []byte("GIF89a"), ""); !errors.As(err, &inv) {
		t.Fatalf("no es imagen: %v", err)
	}
	if _, err := e.svc.SetBrandImage(ctx, e.op, "favicon", pngOf(t, 10, 10), ""); !errors.As(err, &inv) {
		t.Fatalf("tipo raro: %v", err)
	}

	b, err := e.svc.SetBrandImage(ctx, e.op, app.BrandLogo, pngOf(t, 900, 300), "")
	if err != nil {
		t.Fatal(err)
	}
	if len(b.LogoSHA) != 64 || len(b.IconSHA) != 64 || !b.Custom() {
		t.Fatalf("%+v", b)
	}
	logo, err := e.svc.BrandAsset(ctx, app.BrandLogo)
	if err != nil || logo.ContentType != "image/png" || logo.SHA256 != b.LogoSHA {
		t.Fatalf("logo: %v %+v", err, logo)
	}
	ico, err := e.svc.BrandAsset(ctx, "icon")
	if err != nil || ico.ContentType != "image/x-icon" || !bytes.HasPrefix(ico.Data, []byte{0, 0, 1, 0}) {
		t.Fatalf("ícono: %v", err)
	}

	b, err = e.svc.SetBrandImage(ctx, e.op, app.BrandBackground, pngOf(t, 100, 50), "")
	if err != nil || len(b.BackgroundSHA) != 64 {
		t.Fatalf("fondo: %v %+v", err, b)
	}
	if bg, _ := e.svc.BrandAsset(ctx, app.BrandBackground); bg.ContentType != "image/jpeg" {
		t.Fatalf("fondo: %+v", bg)
	}

	// Quitar el logo quita también el ícono.
	b, err = e.svc.DeleteBrandImage(ctx, e.op, app.BrandLogo, "")
	if err != nil || b.LogoSHA != "" || b.IconSHA != "" || b.BackgroundSHA == "" {
		t.Fatalf("%v %+v", err, b)
	}
	if _, err := e.svc.BrandAsset(ctx, "icon"); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("quedó el ícono")
	}
	if b, _ := e.svc.DeleteBrandImage(ctx, e.op, app.BrandBackground, ""); b.BackgroundSHA != "" {
		t.Fatal("quedó el fondo")
	}
}

func TestOverlayBrandNeedsNewAgent(t *testing.T) {
	e := usersEnv(t)
	ctx := context.Background()
	if _, err := e.svc.UpdateBrand(ctx, e.op, brand.Settings{Name: "Soporte Acme"}, ""); err != nil {
		t.Fatal(err)
	}
	// Sin agente publicado (o uno viejo), el overlay no lleva la marca.
	if got := e.svc.OverlayBrand(ctx); got != "" {
		t.Fatalf("sin agente: %q", got)
	}
}
