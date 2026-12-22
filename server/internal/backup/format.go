// Package backup arma y lee los respaldos de Open Connect: un archivo .ocbak con la base
// (tabla por tabla) y los secretos del servidor, cifrado con una contraseña.
//
// Formato:
//
//	"OCBAK1\n"
//	cabecera JSON en una línea: {"v":1,"created":…,"kdf":{"salt","time","memory","threads"},"chunk":…}
//	bloques: uint32 LE largo cifrado · AES-256-GCM(bloque de hasta 1 MiB)
//
// La clave sale de argon2id(contraseña, sal). Cada bloque usa como nonce su número (12
// bytes) y como datos asociados la cabecera y si es el último: no se pueden quitar,
// reordenar ni cortar bloques sin que falle. Adentro va un tar con manifest.json,
// secrets.json y db/<tabla>.
package backup

import (
	"archive/tar"
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"time"

	"golang.org/x/crypto/argon2"
)

const (
	magic     = "OCBAK1\n"
	chunkSize = 1 << 20
	// MinPassword es el largo mínimo de la contraseña de los respaldos.
	MinPassword = 12
	maxFile     = 4 << 30 // tope de lo que se acepta al leer (4 GiB)
)

// Errores.
var (
	ErrNotBackup   = errors.New("no es un respaldo de Open Connect")
	ErrBadPassword = errors.New("contraseña incorrecta o respaldo dañado")
)

type kdf struct {
	Salt    []byte `json:"salt"`
	Time    uint32 `json:"time"`
	Memory  uint32 `json:"memory"` // KiB
	Threads uint8  `json:"threads"`
}

type header struct {
	V       int       `json:"v"`
	Created time.Time `json:"created"`
	KDF     kdf       `json:"kdf"`
	Chunk   int       `json:"chunk"`
}

// Files es el contenido de un respaldo: nombre → datos.
type Files map[string][]byte

func deriveKey(password string, k kdf) []byte {
	return argon2.IDKey([]byte(password), k.Salt, k.Time, k.Memory, k.Threads, 32)
}

func nonce(i uint64) []byte {
	n := make([]byte, 12)
	binary.BigEndian.PutUint64(n[4:], i)
	return n
}

func aad(hdr []byte, last bool) []byte {
	a := append([]byte{}, hdr...)
	if last {
		return append(a, 1)
	}
	return append(a, 0)
}

// Encrypt arma el respaldo cifrado con la contraseña.
func Encrypt(files Files, password string, now time.Time) ([]byte, error) {
	if len(password) < MinPassword {
		return nil, fmt.Errorf("la contraseña de los respaldos tiene que tener %d caracteres o más", MinPassword)
	}
	// Tar en orden fijo (los nombres ordenados).
	var plain bytes.Buffer
	tw := tar.NewWriter(&plain)
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	for _, n := range names {
		if err := tw.WriteHeader(&tar.Header{Name: n, Mode: 0o600, Size: int64(len(files[n])), ModTime: now}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(files[n]); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}

	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	h := header{V: 1, Created: now.UTC(), Chunk: chunkSize, KDF: kdf{Salt: salt, Time: 3, Memory: 64 * 1024, Threads: 2}}
	hdr, err := json.Marshal(h)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(deriveKey(password, h.KDF))
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	out := bytes.NewBufferString(magic)
	out.Write(hdr)
	out.WriteByte('\n')
	data := plain.Bytes()
	for i := uint64(0); ; i++ {
		n := min(len(data), chunkSize)
		last := n == len(data)
		ct := gcm.Seal(nil, nonce(i), data[:n], aad(hdr, last))
		var l [4]byte
		binary.LittleEndian.PutUint32(l[:], uint32(len(ct)))
		out.Write(l[:])
		out.Write(ct)
		data = data[n:]
		if last {
			break
		}
	}
	return out.Bytes(), nil
}

// Created lee la fecha de un respaldo sin la contraseña (de la cabecera).
func Created(b []byte) (time.Time, error) {
	h, _, _, err := readHeader(b)
	return h.Created, err
}

func readHeader(b []byte) (header, []byte, []byte, error) {
	var h header
	if !bytes.HasPrefix(b, []byte(magic)) {
		return h, nil, nil, ErrNotBackup
	}
	rest := b[len(magic):]
	nl := bytes.IndexByte(rest, '\n')
	if nl < 0 || nl > 4096 {
		return h, nil, nil, ErrNotBackup
	}
	hdr := rest[:nl]
	if json.Unmarshal(hdr, &h) != nil || h.V != 1 || len(h.KDF.Salt) < 16 || h.KDF.Time == 0 || h.KDF.Time > 10 ||
		h.KDF.Memory < 8*1024 || h.KDF.Memory > 1024*1024 || h.KDF.Threads == 0 || h.KDF.Threads > 16 || h.Chunk != chunkSize {
		return h, nil, nil, ErrNotBackup
	}
	return h, hdr, rest[nl+1:], nil
}

// Decrypt abre un respaldo con la contraseña y devuelve sus archivos.
func Decrypt(b []byte, password string) (Files, time.Time, error) {
	if len(b) > maxFile {
		return nil, time.Time{}, errors.New("respaldo demasiado grande")
	}
	h, hdr, body, err := readHeader(b)
	if err != nil {
		return nil, time.Time{}, err
	}
	block, err := aes.NewCipher(deriveKey(password, h.KDF))
	if err != nil {
		return nil, time.Time{}, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, time.Time{}, err
	}
	var plain bytes.Buffer
	for i := uint64(0); ; i++ {
		if len(body) < 4 {
			return nil, time.Time{}, ErrBadPassword // cortado
		}
		n := int(binary.LittleEndian.Uint32(body))
		if n > chunkSize+gcm.Overhead() || n > len(body)-4 {
			return nil, time.Time{}, ErrBadPassword
		}
		ct := body[4 : 4+n]
		body = body[4+n:]
		last := len(body) == 0
		pt, err := gcm.Open(nil, nonce(i), ct, aad(hdr, last))
		if err != nil {
			return nil, time.Time{}, ErrBadPassword
		}
		plain.Write(pt)
		if last {
			break
		}
	}
	files := Files{}
	tr := tar.NewReader(&plain)
	for {
		th, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, time.Time{}, ErrBadPassword
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, time.Time{}, ErrBadPassword
		}
		files[th.Name] = data
	}
	return files, h.Created, nil
}
