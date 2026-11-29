package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"soporte/server/internal/brand"
	"soporte/server/internal/store"
)

// Marca propia: la edita un administrador; la usan la página de ayuda, la consola,
// las descargas del agente y los equipos instalados (por la presencia). Se guarda en
// memoria para no leer la BD en cada página.

// Tipos de imagen de la marca que sube el administrador.
const (
	BrandLogo       = "logo"
	BrandBackground = "background"
	brandIcon       = "icon" // se genera a partir del logo
)

// BrandOverlayMinVersion es la primera versión del agente que acepta la marca en el
// overlay (las anteriores rechazan campos desconocidos).
const BrandOverlayMinVersion = "0.10.0"

// Brand devuelve la marca vigente. Si la BD falla, la marca por defecto (las páginas
// no se caen por esto).
func (s *Service) Brand(ctx context.Context) brand.Brand {
	s.brandMu.RLock()
	cur := s.brandCur
	s.brandMu.RUnlock()
	if cur != nil {
		return *cur
	}
	b, err := s.reloadBrand(ctx)
	if err != nil {
		if s.Log != nil {
			s.Log.Error("leer la marca", "err", err)
		}
		return brand.Brand{}
	}
	return b
}

func (s *Service) reloadBrand(ctx context.Context) (brand.Brand, error) {
	js, err := s.Store.Branding(ctx)
	if err != nil {
		return brand.Brand{}, err
	}
	var b brand.Brand
	if err := json.Unmarshal(js, &b.Settings); err != nil {
		return brand.Brand{}, err
	}
	h, err := s.Store.AssetHashes(ctx)
	if err != nil {
		return brand.Brand{}, err
	}
	b.LogoSHA, b.BackgroundSHA, b.IconSHA = h[BrandLogo], h[BrandBackground], h[brandIcon]
	s.brandMu.Lock()
	s.brandCur = &b
	s.brandMu.Unlock()
	return b, nil
}

// UpdateBrand guarda los datos editables de la marca.
func (s *Service) UpdateBrand(ctx context.Context, actor *store.Operator, set brand.Settings, ip string) (brand.Brand, error) {
	if !actor.IsAdmin() {
		return brand.Brand{}, ErrForbidden
	}
	set.Normalize()
	if err := set.Validate(); err != nil {
		return brand.Brand{}, Invalid(err.Error())
	}
	js, err := json.Marshal(set)
	if err != nil {
		return brand.Brand{}, err
	}
	before := s.Brand(ctx)
	if err := s.Store.SaveBranding(ctx, js, actor.ID, s.now()); err != nil {
		return brand.Brand{}, err
	}
	b, err := s.reloadBrand(ctx)
	if err != nil {
		return brand.Brand{}, err
	}
	s.audit(ctx, store.AuditEvent{Type: "brand_updated", Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"name": b.ProductName()}})
	if before.ProductName() != b.ProductName() {
		s.pushBrand(b)
	}
	return b, nil
}

func asset(kind, contentType string, data []byte, s *Service) store.Asset {
	sum := sha256.Sum256(data)
	return store.Asset{Kind: kind, ContentType: contentType, Data: data, SHA256: hex.EncodeToString(sum[:]), UpdatedAt: s.now()}
}

// SetBrandImage procesa y guarda el logo (y el ícono del agente) o el fondo.
func (s *Service) SetBrandImage(ctx context.Context, actor *store.Operator, kind string, data []byte, ip string) (brand.Brand, error) {
	if !actor.IsAdmin() {
		return brand.Brand{}, ErrForbidden
	}
	var assets []store.Asset
	switch kind {
	case BrandLogo:
		png, img, err := brand.Logo(data)
		if err != nil {
			return brand.Brand{}, imageErr(err)
		}
		ico, err := brand.ICO(img)
		if err != nil {
			return brand.Brand{}, err
		}
		assets = []store.Asset{asset(BrandLogo, "image/png", png, s), asset(brandIcon, "image/x-icon", ico, s)}
	case BrandBackground:
		jpg, err := brand.Background(data)
		if err != nil {
			return brand.Brand{}, imageErr(err)
		}
		assets = []store.Asset{asset(BrandBackground, "image/jpeg", jpg, s)}
	default:
		return brand.Brand{}, Invalid("tipo de imagen desconocido")
	}
	if err := s.Store.PutAssets(ctx, assets...); err != nil {
		return brand.Brand{}, err
	}
	return s.brandImageChanged(ctx, actor, kind, "brand_image_set", ip)
}

// DeleteBrandImage quita el logo (y el ícono) o el fondo.
func (s *Service) DeleteBrandImage(ctx context.Context, actor *store.Operator, kind, ip string) (brand.Brand, error) {
	if !actor.IsAdmin() {
		return brand.Brand{}, ErrForbidden
	}
	kinds := []string{kind}
	switch kind {
	case BrandLogo:
		kinds = append(kinds, brandIcon)
	case BrandBackground:
	default:
		return brand.Brand{}, Invalid("tipo de imagen desconocido")
	}
	if err := s.Store.DeleteAssets(ctx, kinds...); err != nil {
		return brand.Brand{}, err
	}
	return s.brandImageChanged(ctx, actor, kind, "brand_image_removed", ip)
}

func (s *Service) brandImageChanged(ctx context.Context, actor *store.Operator, kind, event, ip string) (brand.Brand, error) {
	b, err := s.reloadBrand(ctx)
	if err != nil {
		return brand.Brand{}, err
	}
	s.audit(ctx, store.AuditEvent{Type: event, Actor: actorOf(actor), OperatorID: &actor.ID, IP: optIP(ip),
		Meta: map[string]any{"kind": kind}})
	if kind == BrandLogo {
		s.pushBrand(b)
	}
	return b, nil
}

func imageErr(err error) error {
	if errors.Is(err, brand.ErrImage) {
		return Invalid(err.Error())
	}
	return err
}

// BrandAsset devuelve una imagen de la marca (logo, fondo o ícono).
func (s *Service) BrandAsset(ctx context.Context, kind string) (*store.Asset, error) {
	return s.Store.Asset(ctx, kind)
}

// BrandMsg es el mensaje de presencia con la marca para el agente: el nombre y el
// hash del ícono (vacío = el de Open Connect). El agente baja el ícono por HTTPS y
// comprueba el hash.
type BrandMsg struct {
	Type    string `json:"type"` // "brand"
	Name    string `json:"name"`
	IconSHA string `json:"icon_sha256"`
}

func brandMsg(b brand.Brand) BrandMsg {
	return BrandMsg{Type: "brand", Name: b.ProductName(), IconSHA: b.IconSHA}
}

// pushBrand manda la marca a todos los equipos en línea (los que se conecten después
// la reciben al conectarse, ver PresenceBackend.Ready).
func (s *Service) pushBrand(b brand.Brand) {
	if s.Presence == nil {
		return
	}
	msg := brandMsg(b)
	for _, id := range s.Presence.OnlineIDs() {
		s.Presence.Send(id, msg)
	}
}

// OverlayBrand es el nombre que va en el overlay del agente, solo si hay marca
// propia y el agente publicado ya la entiende.
func (s *Service) OverlayBrand(ctx context.Context) string {
	b := s.Brand(ctx)
	if b.ProductName() == brand.DefaultName {
		return ""
	}
	m, err := s.LatestAgent()
	if err != nil || !versionAtLeast(m.Version, BrandOverlayMinVersion) {
		return ""
	}
	return b.ProductName()
}

// versionAtLeast compara versiones a.b.c numéricamente.
func versionAtLeast(v, min string) bool {
	parse := func(s string) [3]int {
		var out [3]int
		for i, p := range strings.SplitN(s, ".", 3) {
			n, _ := strconv.Atoi(p)
			out[i] = n
		}
		return out
	}
	a, b := parse(v), parse(min)
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return true
}
