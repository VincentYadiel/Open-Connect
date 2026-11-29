package codes

import (
	"bytes"
	"crypto/sha256"
	"testing"
)

func TestGenerateFormatAndSpread(t *testing.T) {
	seen := map[string]bool{}
	firstDigit := map[byte]int{}
	for i := 0; i < 5000; i++ {
		c, err := Generate(nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Normalize(c); err != nil {
			t.Fatalf("código mal formado %q", c)
		}
		seen[c] = true
		firstDigit[c[0]]++
	}
	if len(seen) < 4900 {
		t.Fatalf("demasiadas repeticiones: %d únicos", len(seen))
	}
	// Incluye ceros a la izquierda y todos los dígitos iniciales.
	if len(firstDigit) != 10 {
		t.Fatalf("dígitos iniciales: %v", firstDigit)
	}
}

func TestNormalize(t *testing.T) {
	ok := map[string]string{"123456": "123456", " 123 456 ": "123456", "123-456": "123456", "000001": "000001"}
	for in, want := range ok {
		got, err := Normalize(in)
		if err != nil || got != want {
			t.Errorf("%q → %q %v", in, got, err)
		}
	}
	for _, in := range []string{"", "12345", "1234567", "12a456", "１２３４５６", "123456\x00", "-------------------------------------"} {
		if _, err := Normalize(in); err == nil {
			t.Errorf("%q debía rechazarse", in)
		}
	}
}

func TestHMACIsKeyedAndNotPlainHash(t *testing.T) {
	a := HMAC([]byte("pepper-uno-de-32-bytes-o-mas....."), "123456")
	b := HMAC([]byte("pepper-dos-de-32-bytes-o-mas....."), "123456")
	if bytes.Equal(a, b) {
		t.Fatal("el HMAC no depende del pepper")
	}
	plain := sha256.Sum256([]byte("123456"))
	if bytes.Equal(a, plain[:]) {
		t.Fatal("es un SHA-256 sin clave")
	}
	if !bytes.Equal(a, HMAC([]byte("pepper-uno-de-32-bytes-o-mas....."), "123456")) {
		t.Fatal("no es determinista")
	}
}
