package apk

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"errors"
	"math/big"
	"time"
)

// Esquema de firma v2 de APK (Android 7+; la app pide Android 12):
// https://source.android.com/docs/security/features/apksigning/v2
const (
	sigBlockMagic  = "APK Sig Block 42"
	v2BlockID      = 0x7109871a
	algECDSASHA256 = 0x0201
	chunkSize      = 1 << 20
	eocdMinSize    = 22
)

// NewKey crea una clave ECDSA P-256 y su certificado autofirmado (30 años). Android
// solo exige que la clave sea siempre la misma para poder actualizar la app.
func NewKey(commonName string) (*ecdsa.PrivateKey, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 63))
	if err != nil {
		return nil, nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    now.Add(-time.Hour),
		NotAfter:     now.AddDate(30, 0, 0),
	}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return nil, nil, err
	}
	return key, cert, nil
}

// findEOCD devuelve dónde empieza el fin del directorio central (sin comentario largo).
func findEOCD(b []byte) (int, error) {
	for i := len(b) - eocdMinSize; i >= 0 && i >= len(b)-eocdMinSize-0xffff; i-- {
		if binary.LittleEndian.Uint32(b[i:]) == 0x06054b50 &&
			int(binary.LittleEndian.Uint16(b[i+20:])) == len(b)-i-eocdMinSize {
			return i, nil
		}
	}
	return 0, errors.New("APK sin fin de directorio central")
}

func lp(b []byte) []byte { // con el largo delante (uint32)
	out := make([]byte, 4+len(b))
	binary.LittleEndian.PutUint32(out, uint32(len(b)))
	copy(out[4:], b)
	return out
}

func seq(items ...[]byte) []byte { // secuencia de elementos con su largo
	var buf bytes.Buffer
	for _, it := range items {
		buf.Write(lp(it))
	}
	return lp(buf.Bytes())
}

// contentDigest: SHA-256 por bloques de 1 MiB de las tres partes del APK.
func contentDigest(sections ...[]byte) []byte {
	var chunks [][]byte
	for _, s := range sections {
		for len(s) > 0 {
			n := min(len(s), chunkSize)
			chunks = append(chunks, s[:n])
			s = s[n:]
		}
	}
	top := sha256.New()
	var hdr [5]byte
	hdr[0] = 0x5a
	binary.LittleEndian.PutUint32(hdr[1:], uint32(len(chunks)))
	top.Write(hdr[:])
	for _, c := range chunks {
		h := sha256.New()
		hdr[0] = 0xa5
		binary.LittleEndian.PutUint32(hdr[1:], uint32(len(c)))
		h.Write(hdr[:])
		h.Write(c)
		top.Write(h.Sum(nil))
	}
	return top.Sum(nil)
}

// Sign firma el APK (sin firma v2 previa) con el esquema v2 y devuelve el APK firmado.
func Sign(apk []byte, key *ecdsa.PrivateKey, certDER []byte) ([]byte, error) {
	eocd, err := findEOCD(apk)
	if err != nil {
		return nil, err
	}
	cdOff := int(binary.LittleEndian.Uint32(apk[eocd+16:]))
	cdSize := int(binary.LittleEndian.Uint32(apk[eocd+12:]))
	if cdOff+cdSize != eocd || cdOff < 0 {
		return nil, errors.New("directorio central inesperado")
	}
	if cdOff >= 24 && string(apk[cdOff-16:cdOff]) == sigBlockMagic {
		return nil, errors.New("el APK ya tiene un bloque de firma")
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	digest := contentDigest(apk[:cdOff], apk[cdOff:eocd], apk[eocd:])

	algDigest := make([]byte, 4)
	binary.LittleEndian.PutUint32(algDigest, algECDSASHA256)
	algDigest = append(algDigest, lp(digest)...)
	signedData := append(append(seq(algDigest), seq(certDER)...), lp(nil)...)

	h := sha256.Sum256(signedData)
	sig, err := ecdsa.SignASN1(rand.Reader, key, h[:])
	if err != nil {
		return nil, err
	}
	algSig := make([]byte, 4)
	binary.LittleEndian.PutUint32(algSig, algECDSASHA256)
	algSig = append(algSig, lp(sig)...)

	signer := append(append(lp(signedData), seq(algSig)...), lp(pub)...)
	value := seq(signer)

	// Bloque: tamaño, pares (tamaño, id, valor), tamaño, magia.
	pairLen := 4 + len(value)
	blockSize := 8 + pairLen + 8 + 16 // sin contar el primer campo de tamaño
	var blk bytes.Buffer
	_ = binary.Write(&blk, binary.LittleEndian, uint64(blockSize))
	_ = binary.Write(&blk, binary.LittleEndian, uint64(pairLen))
	_ = binary.Write(&blk, binary.LittleEndian, uint32(v2BlockID))
	blk.Write(value)
	_ = binary.Write(&blk, binary.LittleEndian, uint64(blockSize))
	blk.WriteString(sigBlockMagic)

	out := make([]byte, 0, len(apk)+blk.Len())
	out = append(out, apk[:cdOff]...)
	out = append(out, blk.Bytes()...)
	out = append(out, apk[cdOff:]...)
	// El fin del directorio central apunta ahora al directorio corrido.
	newEOCD := len(out) - (len(apk) - eocd)
	binary.LittleEndian.PutUint32(out[newEOCD+16:], uint32(cdOff+blk.Len()))
	return out, nil
}
