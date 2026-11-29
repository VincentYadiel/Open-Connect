// Package update define el manifiesto firmado de las actualizaciones del agente.
//
// Al publicar, deploy/scripts/publish-agent.sh firma el .exe con una clave Ed25519
// que vive fuera del repo y fuera de los contenedores (~/soporte-signing). El agente
// lleva la clave pública adentro y solo instala binarios con firma válida y de una
// versión mayor a la suya: aunque alguien tome el servidor, no puede instalar un
// programa propio en los equipos.
package update

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"regexp"
)

// Manifest acompaña al .exe publicado (OpenConnect.exe.json).
type Manifest struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"` // hex
	Sig     string `json:"sig"`    // hex, Ed25519 sobre Message(version, sha256)
}

var (
	versionRe = regexp.MustCompile(`^[0-9]{1,5}\.[0-9]{1,5}\.[0-9]{1,5}$`)
	hexRe     = regexp.MustCompile(`^[0-9a-f]+$`)
)

// Message es lo que se firma (igual que en agent/src/update.rs).
func Message(version, sha256hex string) []byte {
	return []byte("OpenConnect-update-v1\n" + version + "\n" + sha256hex)
}

// Valid revisa el formato (no la firma: eso lo hace el agente).
func (m Manifest) Valid() bool {
	return versionRe.MatchString(m.Version) && len(m.SHA256) == 64 && hexRe.MatchString(m.SHA256) &&
		len(m.Sig) == 2*ed25519.SignatureSize && hexRe.MatchString(m.Sig)
}

// Sign firma el .exe y devuelve el manifiesto.
func Sign(seed []byte, exe []byte, version string) (Manifest, error) {
	if len(seed) != ed25519.SeedSize {
		return Manifest{}, errors.New("clave de firma inválida")
	}
	if !versionRe.MatchString(version) {
		return Manifest{}, errors.New("versión inválida (x.y.z)")
	}
	sum := sha256.Sum256(exe)
	h := hex.EncodeToString(sum[:])
	sig := ed25519.Sign(ed25519.NewKeyFromSeed(seed), Message(version, h))
	return Manifest{Version: version, SHA256: h, Sig: hex.EncodeToString(sig)}, nil
}

// Verify comprueba firma y hash (lo usa la herramienta al publicar y las pruebas).
func Verify(pub ed25519.PublicKey, exe []byte, m Manifest) bool {
	if !m.Valid() {
		return false
	}
	sum := sha256.Sum256(exe)
	sig, _ := hex.DecodeString(m.Sig)
	return hex.EncodeToString(sum[:]) == m.SHA256 && ed25519.Verify(pub, Message(m.Version, m.SHA256), sig)
}

// Load lee el manifiesto publicado junto al .exe.
func Load(exePath string) (Manifest, error) {
	var m Manifest
	b, err := os.ReadFile(exePath + ".json")
	if err != nil {
		return m, err
	}
	if err := json.Unmarshal(b, &m); err != nil || !m.Valid() {
		return m, errors.New("manifiesto inválido")
	}
	return m, nil
}
