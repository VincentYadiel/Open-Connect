// Package apk arma la app de Android con la marca del servidor: cambia el nombre (en
// resources.arsc) y el ícono del APK genérico, y lo firma con la clave del servidor
// (esquema de firma v2 de Android). Así cada servidor entrega su propia app sin tener
// las herramientas de Android instaladas.
package apk

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"regexp"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// DefaultName es el nombre con el que se compila la app (android/.../strings.xml).
const DefaultName = "Open Connect"

// MaxName es el largo máximo del nombre (el de la marca, 40 caracteres).
const MaxName = 40

var iconRe = regexp.MustCompile(`^res/mipmap-[a-z0-9-]+/ic_launcher\.png$`)

// Rebrand devuelve el APK src (sin firmar o firmado: la firma vieja se descarta) con el
// nombre name y, si icon no es nil, ese PNG como ícono. El resultado no está firmado.
func Rebrand(src []byte, name string, icon []byte) ([]byte, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > MaxName || !utf8.ValidString(name) {
		return nil, errors.New("nombre inválido")
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return nil, errors.New("nombre inválido")
		}
	}
	if icon != nil && !bytes.HasPrefix(icon, []byte("\x89PNG\r\n\x1a\n")) {
		return nil, errors.New("el ícono no es un PNG")
	}
	zr, err := zip.NewReader(bytes.NewReader(src), int64(len(src)))
	if err != nil {
		return nil, fmt.Errorf("APK: %w", err)
	}
	var out bytes.Buffer
	cw := &countWriter{w: &out}
	zw := zip.NewWriter(cw)
	sawArsc, sawIcon := false, icon == nil
	for _, f := range zr.File {
		if isOldSignature(f.Name) {
			continue
		}
		var data []byte
		switch {
		case f.Name == "resources.arsc":
			raw, err := readAll(f)
			if err != nil {
				return nil, err
			}
			if data, err = ReplaceString(raw, DefaultName, name); err != nil {
				return nil, err
			}
			sawArsc = true
		case icon != nil && iconRe.MatchString(f.Name):
			data = icon
			sawIcon = true
		}
		if data != nil || f.Method == zip.Store {
			if data == nil {
				if data, err = readAll(f); err != nil {
					return nil, err
				}
			}
			if err := writeStored(zw, cw, f, data); err != nil {
				return nil, err
			}
			continue
		}
		// Comprimido y sin cambios: se copia tal cual.
		fh := f.FileHeader
		fh.Flags &^= 0x8 // tamaños en la cabecera, sin descriptor
		fh.Extra = nil
		w, err := zw.CreateRaw(&fh)
		if err != nil {
			return nil, err
		}
		r, err := f.OpenRaw()
		if err != nil {
			return nil, err
		}
		if _, err := io.Copy(w, r); err != nil {
			return nil, err
		}
	}
	if !sawArsc {
		return nil, errors.New("APK sin resources.arsc")
	}
	if !sawIcon {
		return nil, errors.New("APK sin ícono ic_launcher.png")
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// isOldSignature: archivos de una firma v1 (JAR) que ya no vale.
func isOldSignature(name string) bool {
	if !strings.HasPrefix(name, "META-INF/") || strings.Count(name, "/") != 1 {
		return false
	}
	up := strings.ToUpper(name)
	return up == "META-INF/MANIFEST.MF" || strings.HasSuffix(up, ".SF") || strings.HasSuffix(up, ".RSA") ||
		strings.HasSuffix(up, ".EC") || strings.HasSuffix(up, ".DSA")
}

func readAll(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > 64<<20 {
		return nil, errors.New("entrada demasiado grande")
	}
	r, err := f.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, 64<<20))
}

type countWriter struct {
	w io.Writer
	n int64
}

func (c *countWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// writeStored escribe una entrada sin comprimir con los datos alineados a 4 bytes (como
// zipalign: Android exige resources.arsc alineado). El relleno va en un campo extra
// 0xD935 (el que usa zipalign).
func writeStored(zw *zip.Writer, cw *countWriter, f *zip.File, data []byte) error {
	if err := zw.Flush(); err != nil {
		return err
	}
	const hdr = 30
	base := cw.n + hdr + int64(len(f.Name)) + 6 // con el campo extra mínimo
	pad := (4 - base%4) % 4
	extra := make([]byte, 6+pad)
	binary.LittleEndian.PutUint16(extra[0:], 0xD935)
	binary.LittleEndian.PutUint16(extra[2:], uint16(2+pad))
	binary.LittleEndian.PutUint16(extra[4:], 4)
	fh := &zip.FileHeader{
		Name: f.Name, Method: zip.Store, Extra: extra,
		ModifiedTime: f.ModifiedTime, ModifiedDate: f.ModifiedDate,
		CRC32: crc32.ChecksumIEEE(data), CompressedSize64: uint64(len(data)), UncompressedSize64: uint64(len(data)),
	}
	w, err := zw.CreateRaw(fh)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

// ---------- resources.arsc ----------

const (
	resTableType      = 0x0002
	resStringPoolType = 0x0001
	utf8Flag          = 1 << 8
)

// ReplaceString cambia, en la tabla de textos global de resources.arsc, el texto old
// (exacto) por new. Los recursos apuntan a los textos por número, así que el resto de
// la tabla queda igual.
func ReplaceString(arsc []byte, old, new string) ([]byte, error) {
	le := binary.LittleEndian
	if len(arsc) < 12+28 || le.Uint16(arsc[0:]) != resTableType {
		return nil, errors.New("resources.arsc inválido")
	}
	tblHdr := int(le.Uint16(arsc[2:]))
	if tblHdr != 12 || int(le.Uint32(arsc[4:])) != len(arsc) {
		return nil, errors.New("resources.arsc inválido")
	}
	pool := arsc[tblHdr:]
	if le.Uint16(pool[0:]) != resStringPoolType {
		return nil, errors.New("resources.arsc sin tabla de textos")
	}
	poolHdr := int(le.Uint16(pool[2:]))
	poolSize := int(le.Uint32(pool[4:]))
	count := int(le.Uint32(pool[8:]))
	styles := int(le.Uint32(pool[12:]))
	flags := le.Uint32(pool[16:])
	stringsStart := int(le.Uint32(pool[20:]))
	if poolHdr != 28 || poolSize > len(pool) || styles != 0 || count > 1<<16 || stringsStart > poolSize ||
		poolHdr+4*count > stringsStart {
		return nil, errors.New("tabla de textos no soportada")
	}
	utf8Pool := flags&utf8Flag != 0
	strs := make([]string, count)
	for i := range count {
		off := stringsStart + int(le.Uint32(pool[poolHdr+4*i:]))
		s, err := readPoolString(pool[:poolSize], off, utf8Pool)
		if err != nil {
			return nil, err
		}
		strs[i] = s
	}
	found := false
	for i, s := range strs {
		if s == old {
			strs[i] = new
			found = true
		}
	}
	if !found {
		return nil, fmt.Errorf("resources.arsc no tiene %q", old)
	}
	// Tabla nueva: misma cabecera (sin estilos), desplazamientos y textos.
	var data bytes.Buffer
	offs := make([]uint32, count)
	for i, s := range strs {
		offs[i] = uint32(data.Len())
		writePoolString(&data, s, utf8Pool)
	}
	for data.Len()%4 != 0 {
		data.WriteByte(0)
	}
	newStart := poolHdr + 4*count
	newSize := newStart + data.Len()
	np := make([]byte, newSize)
	copy(np, pool[:poolHdr])
	le.PutUint32(np[4:], uint32(newSize))
	le.PutUint32(np[20:], uint32(newStart))
	le.PutUint32(np[24:], 0) // stylesStart
	for i, o := range offs {
		le.PutUint32(np[poolHdr+4*i:], o)
	}
	copy(np[newStart:], data.Bytes())

	rest := arsc[tblHdr+poolSize:]
	out := make([]byte, 0, tblHdr+len(np)+len(rest))
	out = append(out, arsc[:tblHdr]...)
	out = append(out, np...)
	out = append(out, rest...)
	le.PutUint32(out[4:], uint32(len(out)))
	return out, nil
}

// Largo en la tabla: 1 byte si cabe en 7 bits (u8) o 15 bits (u16); si no, 2 (o 2 u16).
func readLen8(b []byte, p int) (int, int, error) {
	if p >= len(b) {
		return 0, 0, errors.New("tabla de textos corta")
	}
	n := int(b[p])
	if n&0x80 == 0 {
		return n, p + 1, nil
	}
	if p+1 >= len(b) {
		return 0, 0, errors.New("tabla de textos corta")
	}
	return (n&0x7f)<<8 | int(b[p+1]), p + 2, nil
}

func readLen16(b []byte, p int) (int, int, error) {
	if p+2 > len(b) {
		return 0, 0, errors.New("tabla de textos corta")
	}
	n := int(binary.LittleEndian.Uint16(b[p:]))
	if n&0x8000 == 0 {
		return n, p + 2, nil
	}
	if p+4 > len(b) {
		return 0, 0, errors.New("tabla de textos corta")
	}
	return (n&0x7fff)<<16 | int(binary.LittleEndian.Uint16(b[p+2:])), p + 4, nil
}

func readPoolString(b []byte, p int, utf8Pool bool) (string, error) {
	if utf8Pool {
		_, p, err := readLen8(b, p) // largo en UTF-16
		if err != nil {
			return "", err
		}
		n, p, err := readLen8(b, p) // largo en bytes
		if err != nil {
			return "", err
		}
		if p+n > len(b) {
			return "", errors.New("tabla de textos corta")
		}
		return string(b[p : p+n]), nil
	}
	n, p, err := readLen16(b, p)
	if err != nil {
		return "", err
	}
	if p+2*n > len(b) {
		return "", errors.New("tabla de textos corta")
	}
	u := make([]uint16, n)
	for i := range n {
		u[i] = binary.LittleEndian.Uint16(b[p+2*i:])
	}
	return string(utf16.Decode(u)), nil
}

func writeLen8(w *bytes.Buffer, n int) {
	if n > 0x7f {
		w.WriteByte(byte(0x80 | n>>8))
	}
	w.WriteByte(byte(n))
}

func writePoolString(w *bytes.Buffer, s string, utf8Pool bool) {
	u := utf16.Encode([]rune(s))
	if utf8Pool {
		writeLen8(w, len(u))
		writeLen8(w, len(s))
		w.WriteString(s)
		w.WriteByte(0)
		return
	}
	var b [2]byte
	if len(u) > 0x7fff {
		binary.LittleEndian.PutUint16(b[:], uint16(0x8000|len(u)>>16))
		w.Write(b[:])
	}
	binary.LittleEndian.PutUint16(b[:], uint16(len(u)))
	w.Write(b[:])
	for _, c := range u {
		binary.LittleEndian.PutUint16(b[:], c)
		w.Write(b[:])
	}
	w.Write([]byte{0, 0})
}
