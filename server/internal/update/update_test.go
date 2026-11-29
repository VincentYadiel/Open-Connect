package update

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestSignVerifyLoad(t *testing.T) {
	seed := make([]byte, 32)
	_, _ = rand.Read(seed)
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	exe := []byte("MZ programa")
	m, err := Sign(seed, exe, "1.2.3")
	if err != nil || !Verify(pub, exe, m) {
		t.Fatalf("%+v %v", m, err)
	}
	if Verify(pub, []byte("MZ otro"), m) {
		t.Fatal("otro binario aceptado")
	}
	bad := m
	bad.Version = "1.2.4"
	if Verify(pub, exe, bad) {
		t.Fatal("versión cambiada aceptada")
	}
	if _, err := Sign(seed, exe, "1.2"); err == nil {
		t.Fatal("versión inválida aceptada")
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "OpenConnect.exe")
	b, _ := json.Marshal(m)
	_ = os.WriteFile(p+".json", b, 0o644)
	got, err := Load(p)
	if err != nil || got != m {
		t.Fatalf("%+v %v", got, err)
	}
	_ = os.WriteFile(p+".json", []byte(`{"version":"x"}`), 0o644)
	if _, err := Load(p); err == nil {
		t.Fatal("manifiesto inválido aceptado")
	}
}
