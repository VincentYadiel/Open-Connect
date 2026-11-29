// Package tokens genera secretos aleatorios de 32 bytes y su hash para guardarlos.
package tokens

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
)

// Size es la cantidad de bytes aleatorios de cada token.
const Size = 32

// ErrMalformed indica un token con formato inválido.
var ErrMalformed = errors.New("token mal formado")

// New devuelve un token aleatorio (base64url sin relleno, 43 caracteres).
func New() (string, error) {
	b := make([]byte, Size)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// Hash devuelve el SHA-256 del token tal como se guarda en la base. Rechaza tokens
// que no tengan el formato esperado, para no consultar la base con basura.
func Hash(tok string) ([]byte, error) {
	if len(tok) != 43 {
		return nil, ErrMalformed
	}
	raw, err := base64.RawURLEncoding.DecodeString(tok)
	if err != nil || len(raw) != Size {
		return nil, ErrMalformed
	}
	h := sha256.Sum256(raw)
	return h[:], nil
}
