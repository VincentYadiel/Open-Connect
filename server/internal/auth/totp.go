package auth

import (
	"bytes"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"image/png"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

// TOTP: 6 dígitos, 30 s, SHA-1 (lo que soportan todas las apps de autenticación).
const (
	totpPeriod = 30
	totpSkew   = 1 // acepta el paso anterior y el siguiente
)

var totpOpts = totp.ValidateOpts{Period: totpPeriod, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1}

// NewTOTP genera un secreto nuevo y su URI otpauth:// para la app de autenticación.
func NewTOTP(issuer, account string) (secret, uri string, err error) {
	k, err := totp.Generate(totp.GenerateOpts{
		Issuer: issuer, AccountName: account, Period: totpPeriod, SecretSize: 20,
		Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil {
		return "", "", err
	}
	return k.Secret(), k.URL(), nil
}

// QRDataURL devuelve el código QR del URI otpauth:// como imagen PNG en una URL
// data: (la CSP de la consola permite imágenes data:). Lleva el secreto: solo va en
// respuestas sin caché, igual que la clave escrita.
func QRDataURL(uri string) (string, error) {
	if !strings.HasPrefix(uri, "otpauth://totp/") {
		return "", errors.New("URI TOTP inválido")
	}
	k, err := otp.NewKeyFromURL(uri)
	if err != nil {
		return "", err
	}
	img, err := k.Image(240, 240)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}

// TOTPStep devuelve el número de paso de un instante.
func TOTPStep(t time.Time) int64 { return t.Unix() / totpPeriod }

// MatchTOTP devuelve el paso al que corresponde el código, o ok=false. Quien llama
// debe rechazar pasos iguales o anteriores al último usado (anti-replay).
func MatchTOTP(secret, code string, now time.Time) (step int64, ok bool) {
	if len(code) != 6 {
		return 0, false
	}
	cur := TOTPStep(now)
	matched := int64(0)
	found := 0
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		s := cur + d
		want, err := totp.GenerateCodeCustom(secret, time.Unix(s*totpPeriod, 0).UTC(), totpOpts)
		if err != nil {
			return 0, false
		}
		// Sin cortocircuito: se comparan todos los pasos para no filtrar tiempos.
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && found == 0 {
			matched, found = s, 1
		}
	}
	return matched, found == 1
}

// TOTPCode genera el código de un instante (solo para pruebas y herramientas de laboratorio).
func TOTPCode(secret string, t time.Time) (string, error) {
	return totp.GenerateCodeCustom(secret, t, totpOpts)
}
