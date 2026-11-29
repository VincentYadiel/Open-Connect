// Package auth tiene las primitivas de autenticación del operador: contraseñas con
// argon2id, TOTP con anti-replay y cifrado del secreto TOTP con AES-256-GCM.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/argon2"
)

// Parámetros argon2id (RFC 9106, perfil de memoria moderada).
type Params struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	KeyLen  uint32
	SaltLen int
}

// DefaultParams son los parámetros de producción.
var DefaultParams = Params{Memory: 64 * 1024, Time: 3, Threads: 2, KeyLen: 32, SaltLen: 16}

// MinPasswordLen es la longitud mínima de contraseña del operador.
const MinPasswordLen = 12

// ErrMismatch indica contraseña incorrecta.
var ErrMismatch = errors.New("contraseña incorrecta")

// HashPassword devuelve el hash en formato PHC: $argon2id$v=19$m=..,t=..,p=..$salt$hash.
func HashPassword(password string, p Params) (string, error) {
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

// VerifyPassword compara en tiempo constante.
func VerifyPassword(password, encoded string) error {
	parts := strings.Split(encoded, "$")
	if len(parts) != 6 || parts[1] != "argon2id" {
		return errors.New("hash con formato inválido")
	}
	var v int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &v); err != nil || v != argon2.Version {
		return errors.New("versión de argon2 no soportada")
	}
	var p Params
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &p.Memory, &p.Time, &p.Threads); err != nil {
		return errors.New("parámetros argon2 inválidos")
	}
	b64 := base64.RawStdEncoding
	salt, err := b64.DecodeString(parts[4])
	if err != nil {
		return errors.New("sal inválida")
	}
	want, err := b64.DecodeString(parts[5])
	if err != nil {
		return errors.New("hash inválido")
	}
	got := argon2.IDKey([]byte(password), salt, p.Time, p.Memory, p.Threads, uint32(len(want)))
	if subtle.ConstantTimeCompare(got, want) != 1 {
		return ErrMismatch
	}
	return nil
}

// dummyHash se usa para gastar el mismo tiempo cuando el usuario no existe.
var dummyHash, _ = HashPassword("contraseña-que-nadie-usa", DefaultParams)

// BurnTime ejecuta una verificación falsa con el costo de una real.
func BurnTime(password string) { _ = VerifyPassword(password, dummyHash) }
