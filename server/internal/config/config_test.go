package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func env(m map[string]string) Getenv { return func(k string) string { return m[k] } }

func base() map[string]string {
	return map[string]string{
		"DATABASE_URL": "postgres://u@db/x",
		"PUBLIC_HOST":  "ayuda.example.test",
		"CONSOLE_HOST": "consola.example.test",
		"PEPPER":       strings.Repeat("ab", 32),
		"TOTP_ENC_KEY": strings.Repeat("cd", 32),
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := LoadFrom(env(base()))
	if err != nil {
		t.Fatal(err)
	}
	if c.CodeTTL != 10*time.Minute || c.TicketTTL != 15*time.Minute || c.WSTokenTTL != 30*time.Second {
		t.Fatalf("TTL por defecto incorrectos: %+v", c)
	}
	if c.AuditRetention != 365*24*time.Hour {
		t.Fatalf("retención: %v", c.AuditRetention)
	}
	if len(c.Pepper) != 32 || len(c.TOTPEncKey) != 32 {
		t.Fatal("claves mal decodificadas")
	}
	if c.ConsoleOrigin() != "https://consola.example.test" {
		t.Fatal(c.ConsoleOrigin())
	}
}

func TestSecretFromFile(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "pepper")
	if err := os.WriteFile(p, []byte(strings.Repeat("ef", 40)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	m := base()
	delete(m, "PEPPER")
	m["PEPPER_FILE"] = p
	c, err := LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Pepper) != 40 {
		t.Fatalf("pepper len %d", len(c.Pepper))
	}
}

func TestErrorsDoNotLeakSecrets(t *testing.T) {
	m := base()
	m["TOTP_ENC_KEY"] = "secreto-super-raro-no-es-clave"
	_, err := LoadFrom(env(m))
	if err == nil {
		t.Fatal("se esperaba error")
	}
	if strings.Contains(err.Error(), "secreto-super-raro") {
		t.Fatal("el error filtra el valor del secreto")
	}
}

func TestValidation(t *testing.T) {
	cases := map[string]func(map[string]string){
		"sin host":        func(m map[string]string) { delete(m, "PUBLIC_HOST") },
		"hosts iguales":   func(m map[string]string) { m["CONSOLE_HOST"] = m["PUBLIC_HOST"] },
		"pepper corto":    func(m map[string]string) { m["PEPPER"] = "abcd" },
		"clave totp 16":   func(m map[string]string) { m["TOTP_ENC_KEY"] = strings.Repeat("ab", 16) },
		"cidr inválido":   func(m map[string]string) { m["TRUSTED_PROXY_CIDRS"] = "10.0.0.0/33" },
		"duración mala":   func(m map[string]string) { m["CODE_TTL"] = "diez" },
		"sin base datos":  func(m map[string]string) { delete(m, "DATABASE_URL") },
		"esquema extraño": func(m map[string]string) { m["PUBLIC_SCHEME"] = "ftp" },
	}
	for name, mut := range cases {
		t.Run(name, func(t *testing.T) {
			m := base()
			mut(m)
			if _, err := LoadFrom(env(m)); err == nil {
				t.Fatal("se esperaba error")
			}
		})
	}
}

func TestTrustedProxies(t *testing.T) {
	m := base()
	m["TRUSTED_PROXY_CIDRS"] = "172.30.10.0/24, 127.0.0.1/32"
	c, err := LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.TrustedProxies) != 2 {
		t.Fatal(c.TrustedProxies)
	}
}

func TestPublicHostAliases(t *testing.T) {
	m := base()
	m["PUBLIC_HOST_ALIASES"] = " ayuda.viejo.test , soporte.viejo.test:8443 ,"
	c, err := LoadFrom(env(m))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.PublicHostAliases) != 2 {
		t.Fatalf("%v", c.PublicHostAliases)
	}
	for in, want := range map[string]string{
		"ayuda.example.test": "ayuda.example.test", "AYUDA.EXAMPLE.TEST:443": "ayuda.example.test",
		"ayuda.viejo.test": "ayuda.viejo.test", "soporte.viejo.test": "soporte.viejo.test:8443",
		"consola.example.test": "", "otro.test": "", "": "",
	} {
		if got := c.PublicHostFor(in); got != want {
			t.Errorf("%q → %q, quería %q", in, got, want)
		}
	}
	if c.AgentWSURLFor("ayuda.viejo.test") != "wss://ayuda.viejo.test/ws/agent" || c.OriginFor("x.test") != "https://x.test" {
		t.Fatal("URLs")
	}
	for _, bad := range []string{"ayuda.example.test", "consola.example.test", "a/b", "x y", "u@h"} {
		m["PUBLIC_HOST_ALIASES"] = bad
		if _, err := LoadFrom(env(m)); err == nil {
			t.Errorf("aceptó %q", bad)
		}
	}
}
