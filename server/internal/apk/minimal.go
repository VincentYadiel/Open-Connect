package apk

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
)

// MinimalARSC arma un resources.arsc con solo la tabla de textos global (UTF-8 o
// UTF-16) y un «paquete» de relleno detrás. Para pruebas.
func MinimalARSC(strs []string, utf8Pool bool) []byte {
	var data bytes.Buffer
	offs := make([]uint32, len(strs))
	for i, s := range strs {
		offs[i] = uint32(data.Len())
		writePoolString(&data, s, utf8Pool)
	}
	for data.Len()%4 != 0 {
		data.WriteByte(0)
	}
	le := binary.LittleEndian
	start := 28 + 4*len(strs)
	pool := make([]byte, start+data.Len())
	le.PutUint16(pool[0:], resStringPoolType)
	le.PutUint16(pool[2:], 28)
	le.PutUint32(pool[4:], uint32(len(pool)))
	le.PutUint32(pool[8:], uint32(len(strs)))
	if utf8Pool {
		le.PutUint32(pool[16:], utf8Flag)
	}
	le.PutUint32(pool[20:], uint32(start))
	for i, o := range offs {
		le.PutUint32(pool[28+4*i:], o)
	}
	copy(pool[start:], data.Bytes())
	out := make([]byte, 12)
	le.PutUint16(out[0:], resTableType)
	le.PutUint16(out[2:], 12)
	le.PutUint32(out[8:], 1)
	out = append(append(out, pool...), []byte("PAQUETE-FALSO-QUE-NO-SE-TOCA")...)
	le.PutUint32(out[4:], uint32(len(out)))
	return out
}

// MinimalAPK arma un APK de prueba con lo que toca Rebrand: comprimidos, sin comprimir,
// el ícono, resources.arsc y restos de una firma v1. No se instala en un teléfono.
func MinimalAPK() []byte {
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	add := func(name string, m uint16, data []byte) {
		w, _ := zw.CreateHeader(&zip.FileHeader{Name: name, Method: m})
		_, _ = w.Write(data)
	}
	add("AndroidManifest.xml", zip.Deflate, bytes.Repeat([]byte("manifiesto "), 100))
	add("classes.dex", zip.Deflate, bytes.Repeat([]byte("dex "), 5000))
	add("res/mipmap-xxxhdpi-v4/ic_launcher.png", zip.Store, []byte("\x89PNG\r\n\x1a\nviejo"))
	add("resources.arsc", zip.Store, MinimalARSC([]string{"res/a.xml", DefaultName}, true))
	add("META-INF/CERT.SF", zip.Deflate, []byte("firma vieja"))
	add("META-INF/okhttp.kotlin_module", zip.Store, []byte("se queda"))
	_ = zw.Close()
	return b.Bytes()
}
