// Package passkeytest tiene un autenticador WebAuthn por software (ES256, sin
// atestación) para probar el registro y el login con passkeys sin navegador.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"

	"github.com/go-webauthn/webauthn/protocol/webauthncbor"
)

const (
	flagUP = 0x01 // usuario presente
	flagUV = 0x04 // usuario verificado
	flagAT = 0x40 // datos de la credencial incluidos
)

// Authenticator es una passkey de prueba ligada a un RP y un origen.
type Authenticator struct {
	RPID, Origin string
	CredID       []byte
	key          *ecdsa.PrivateKey
	count        uint32
}

// New crea un autenticador con una clave P-256 nueva.
func New(rpID, origin string) *Authenticator {
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	return &Authenticator{RPID: rpID, Origin: origin, CredID: id, key: k}
}

var b64 = base64.RawURLEncoding

// challenge saca el desafío de las opciones (JSON de protocol.CredentialCreation o
// protocol.CredentialAssertion).
func challenge(options []byte) (string, error) {
	var o struct {
		PublicKey struct {
			Challenge string `json:"challenge"`
		} `json:"publicKey"`
	}
	if err := json.Unmarshal(options, &o); err != nil {
		return "", err
	}
	if o.PublicKey.Challenge == "" {
		return "", errors.New("opciones sin desafío")
	}
	return o.PublicKey.Challenge, nil
}

func (a *Authenticator) clientData(typ, chal string) []byte {
	b, _ := json.Marshal(map[string]any{"type": typ, "challenge": chal, "origin": a.Origin, "crossOrigin": false})
	return b
}

func (a *Authenticator) authData(flags byte, attested []byte) []byte {
	h := sha256.Sum256([]byte(a.RPID))
	d := append([]byte{}, h[:]...)
	d = append(d, flags)
	d = binary.BigEndian.AppendUint32(d, a.count)
	return append(d, attested...)
}

func (a *Authenticator) coseKey() []byte {
	pub := a.key.PublicKey
	b, err := webauthncbor.Marshal(map[int64]any{
		1:  int64(2),  // kty: EC2
		3:  int64(-7), // alg: ES256
		-1: int64(1),  // crv: P-256
		-2: pub.X.FillBytes(make([]byte, 32)),
		-3: pub.Y.FillBytes(make([]byte, 32)),
	})
	if err != nil {
		panic(err)
	}
	return b
}

// Register responde unas opciones de registro con la credencial nueva (cuerpo JSON
// como el que arma el navegador con PublicKeyCredential).
func (a *Authenticator) Register(options []byte) ([]byte, error) {
	chal, err := challenge(options)
	if err != nil {
		return nil, err
	}
	att := make([]byte, 16) // AAGUID en cero
	att = binary.BigEndian.AppendUint16(att, uint16(len(a.CredID)))
	att = append(att, a.CredID...)
	att = append(att, a.coseKey()...)
	ad := a.authData(flagUP|flagUV|flagAT, att)
	obj, err := webauthncbor.Marshal(map[string]any{"fmt": "none", "attStmt": map[string]any{}, "authData": ad})
	if err != nil {
		return nil, err
	}
	id := b64.EncodeToString(a.CredID)
	return json.Marshal(map[string]any{
		"id": id, "rawId": id, "type": "public-key",
		"response": map[string]any{
			"attestationObject": b64.EncodeToString(obj),
			"clientDataJSON":    b64.EncodeToString(a.clientData("webauthn.create", chal)),
		},
	})
}

// Assert responde unas opciones de login firmando el desafío.
func (a *Authenticator) Assert(options []byte) ([]byte, error) {
	chal, err := challenge(options)
	if err != nil {
		return nil, err
	}
	a.count++
	ad := a.authData(flagUP|flagUV, nil)
	cd := a.clientData("webauthn.get", chal)
	ch := sha256.Sum256(cd)
	digest := sha256.Sum256(append(append([]byte{}, ad...), ch[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, digest[:])
	if err != nil {
		return nil, err
	}
	id := b64.EncodeToString(a.CredID)
	return json.Marshal(map[string]any{
		"id": id, "rawId": id, "type": "public-key",
		"response": map[string]any{
			"authenticatorData": b64.EncodeToString(ad),
			"clientDataJSON":    b64.EncodeToString(cd),
			"signature":         b64.EncodeToString(sig),
		},
	})
}

// Rewind baja el contador de firmas (simula una passkey clonada).
func (a *Authenticator) Rewind() { a.count = 0 }
