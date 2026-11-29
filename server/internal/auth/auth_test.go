package auth

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

var fast = Params{Memory: 1024, Time: 1, Threads: 1, KeyLen: 32, SaltLen: 16}

func TestPassword(t *testing.T) {
	h, err := HashPassword("correct horse battery", fast)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=1024,t=1,p=1$") {
		t.Fatal(h)
	}
	if err := VerifyPassword("correct horse battery", h); err != nil {
		t.Fatal(err)
	}
	if err := VerifyPassword("Correct horse battery", h); err != ErrMismatch {
		t.Fatal("contraseña incorrecta aceptada")
	}
	h2, _ := HashPassword("correct horse battery", fast)
	if h == h2 {
		t.Fatal("la sal no es aleatoria")
	}
	for _, bad := range []string{"", "$argon2i$v=19$m=1,t=1,p=1$a$b", "$argon2id$v=19$m=x$a$b"} {
		if VerifyPassword("x", bad) == nil {
			t.Fatalf("hash inválido aceptado: %q", bad)
		}
	}
}

func TestTOTPWindow(t *testing.T) {
	secret, uri, err := NewTOTP("Soporte", "vincent")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uri, "otpauth://totp/Soporte:vincent?") {
		t.Fatal(uri)
	}
	now := time.Date(2026, 11, 27, 12, 0, 15, 0, time.UTC)
	cur := TOTPStep(now)
	for _, d := range []int64{-1, 0, 1} {
		code, _ := TOTPCode(secret, time.Unix((cur+d)*30, 0))
		step, ok := MatchTOTP(secret, code, now)
		if !ok || step != cur+d {
			t.Fatalf("desfase %d no aceptado (step %d)", d, step)
		}
	}
	for _, d := range []int64{-2, 2} {
		code, _ := TOTPCode(secret, time.Unix((cur+d)*30, 0))
		// Puede coincidir por casualidad con un paso válido (1 en 10⁶); se ignora ese caso.
		if step, ok := MatchTOTP(secret, code, now); ok && (step < cur-1 || step > cur+1) {
			t.Fatalf("desfase %d aceptado", d)
		}
	}
	if _, ok := MatchTOTP(secret, "12345", now); ok {
		t.Fatal("código corto aceptado")
	}
}

func TestSecretBox(t *testing.T) {
	key := bytes.Repeat([]byte{7}, 32)
	sealed, err := Seal(key, []byte("JBSWY3DPEHPK3PXP"), []byte("vincent"))
	if err != nil {
		t.Fatal(err)
	}
	pt, err := Open(key, sealed, []byte("vincent"))
	if err != nil || string(pt) != "JBSWY3DPEHPK3PXP" {
		t.Fatal(err)
	}
	if _, err := Open(key, sealed, []byte("otro")); err == nil {
		t.Fatal("AAD distinta aceptada")
	}
	if _, err := Open(bytes.Repeat([]byte{8}, 32), sealed, []byte("vincent")); err == nil {
		t.Fatal("clave distinta aceptada")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := Open(key, sealed, []byte("vincent")); err == nil {
		t.Fatal("texto alterado aceptado")
	}
}
