// Package codes genera y protege los códigos de soporte de 6 dígitos.
package codes

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math/big"
	"strings"
)

// Length es la cantidad de dígitos del código.
const Length = 6

var max = big.NewInt(1_000_000)

// ErrInvalidFormat indica que la entrada no son exactamente 6 dígitos.
var ErrInvalidFormat = errors.New("el código debe tener 6 dígitos")

// Generate devuelve un código uniforme de 6 dígitos usando r (crypto/rand en producción).
func Generate(r io.Reader) (string, error) {
	if r == nil {
		r = rand.Reader
	}
	n, err := rand.Int(r, max)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// Normalize quita espacios y guiones y valida que queden 6 dígitos ASCII.
func Normalize(in string) (string, error) {
	if len(in) > 32 {
		return "", ErrInvalidFormat
	}
	var b strings.Builder
	for _, c := range in {
		switch {
		case c >= '0' && c <= '9':
			b.WriteRune(c)
		case c == ' ' || c == '-' || c == '\t':
		default:
			return "", ErrInvalidFormat
		}
	}
	if b.Len() != Length {
		return "", ErrInvalidFormat
	}
	return b.String(), nil
}

// HMAC devuelve HMAC-SHA256(pepper, código). Es lo único que se guarda del código:
// con solo 10⁶ combinaciones, un hash sin clave se invertiría al instante.
func HMAC(pepper []byte, code string) []byte {
	m := hmac.New(sha256.New, pepper)
	m.Write([]byte("support-code:v1:"))
	m.Write([]byte(code))
	return m.Sum(nil)
}
