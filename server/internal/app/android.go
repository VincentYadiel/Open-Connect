package app

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"soporte/server/internal/apk"
	"soporte/server/internal/auth"
	"soporte/server/internal/brand"
	"soporte/server/internal/store"
)

// ErrNoAndroidApp: el servidor no tiene la app de Android (OpenConnect.apk junto al agente).
var ErrNoAndroidApp = errors.New("la app de Android no está disponible en este servidor")

const androidKeySetting = "android_signing_key"

var androidKeyAAD = []byte("android-signing-key")

// androidKey es la clave con la que este servidor firma su app. Se crea la primera vez
// y se guarda en la base, cifrada con TOTP_ENC_KEY (va en los respaldos de la base).
// Android solo deja actualizar la app si la firma es de la misma clave.
type androidKey struct {
	Key  []byte `json:"key"`  // PKCS#8
	Cert []byte `json:"cert"` // X.509 DER
}

type androidCache struct {
	mu    sync.Mutex
	keyMu sync.Mutex
	id    string // hash del APK genérico + nombre + logo
	apk   []byte
	at    time.Time
	key   *ecdsa.PrivateKey
	cert  []byte
}

// AndroidAppPath es el APK genérico (sin la marca): junto al agente de Windows.
func (s *Service) AndroidAppPath() string {
	return filepath.Join(filepath.Dir(s.Cfg.AgentExePath), "OpenConnect.apk")
}

func (s *Service) androidSigningKey(ctx context.Context) (*ecdsa.PrivateKey, []byte, error) {
	c := &s.android
	c.keyMu.Lock()
	defer c.keyMu.Unlock()
	if c.key != nil {
		return c.key, c.cert, nil
	}
	sealed, err := s.Store.Setting(ctx, androidKeySetting)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, nil, err
	}
	if err == nil {
		var w struct{ Sealed []byte }
		if err := json.Unmarshal(sealed, &w); err != nil {
			return nil, nil, err
		}
		raw, err := auth.Open(s.Cfg.TOTPEncKey, w.Sealed, androidKeyAAD)
		if err != nil {
			return nil, nil, err
		}
		var k androidKey
		if err := json.Unmarshal(raw, &k); err != nil {
			return nil, nil, err
		}
		pk, err := x509.ParsePKCS8PrivateKey(k.Key)
		if err != nil {
			return nil, nil, err
		}
		key, ok := pk.(*ecdsa.PrivateKey)
		if !ok {
			return nil, nil, errors.New("clave de Android inesperada")
		}
		c.key, c.cert = key, k.Cert
		return key, k.Cert, nil
	}
	key, cert, err := apk.NewKey(s.Brand(ctx).ProductName())
	if err != nil {
		return nil, nil, err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, err
	}
	raw, _ := json.Marshal(androidKey{Key: der, Cert: cert})
	enc, err := auth.Seal(s.Cfg.TOTPEncKey, raw, androidKeyAAD)
	if err != nil {
		return nil, nil, err
	}
	// La tabla de ajustes guarda JSON: la clave cifrada va en base64.
	value, _ := json.Marshal(struct{ Sealed []byte }{enc})
	if err := s.Store.SaveSetting(ctx, androidKeySetting, value, nil, s.now()); err != nil {
		return nil, nil, err
	}
	if s.Log != nil {
		s.Log.Info("app de Android: clave de firma nueva")
	}
	c.key, c.cert = key, cert
	return key, cert, nil
}

// AndroidApp devuelve la app de Android con el nombre y el logo de la marca, firmada con
// la clave de este servidor. Se arma la primera vez y cada vez que cambian la app, el
// nombre o el logo.
func (s *Service) AndroidApp(ctx context.Context) ([]byte, time.Time, error) {
	src, err := os.ReadFile(s.AndroidAppPath())
	if err != nil {
		return nil, time.Time{}, ErrNoAndroidApp
	}
	name := s.Brand(ctx).ProductName()
	var icon []byte
	logoHash := ""
	if logo, err := s.Store.Asset(ctx, BrandLogo); err == nil {
		if icon, err = brand.AndroidIcon(logo.Data); err != nil {
			icon = nil // con un logo que no sirve, el ícono de siempre
		} else {
			logoHash = logo.SHA256
		}
	}
	sum := sha256.Sum256(src)
	id := hex.EncodeToString(sum[:]) + "|" + name + "|" + logoHash

	c := &s.android
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.id == id && c.apk != nil {
		return c.apk, c.at, nil
	}
	key, cert, err := s.androidSigningKey(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	un, err := apk.Rebrand(src, name, icon)
	if err != nil {
		return nil, time.Time{}, err
	}
	signed, err := apk.Sign(un, key, cert)
	if err != nil {
		return nil, time.Time{}, err
	}
	c.id, c.apk, c.at = id, signed, s.now()
	return signed, c.at, nil
}

// AndroidAppReader es AndroidApp como lector (para servirlo con rangos).
func (s *Service) AndroidAppReader(ctx context.Context) (*bytes.Reader, time.Time, error) {
	b, at, err := s.AndroidApp(ctx)
	if err != nil {
		return nil, time.Time{}, err
	}
	return bytes.NewReader(b), at, nil
}
