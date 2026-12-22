package apk

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"os"
	"strings"
	"testing"
)

func arscWith(t *testing.T, strs []string, utf8Pool bool) []byte {
	t.Helper()
	return MinimalARSC(strs, utf8Pool)
}

func poolStrings(t *testing.T, arsc []byte) []string {
	t.Helper()
	le := binary.LittleEndian
	pool := arsc[12:]
	n := int(le.Uint32(pool[8:]))
	start := int(le.Uint32(pool[20:]))
	utf8Pool := le.Uint32(pool[16:])&utf8Flag != 0
	var out []string
	for i := range n {
		s, err := readPoolString(pool[:le.Uint32(pool[4:])], start+int(le.Uint32(pool[28+4*i:])), utf8Pool)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestReplaceString(t *testing.T) {
	long := strings.Repeat("x", 200) // largos de 2 bytes
	for _, u8 := range []bool{true, false} {
		in := arscWith(t, []string{"res/a.xml", DefaultName, long}, u8)
		out, err := ReplaceString(in, DefaultName, "Soporte Ñandú Técnico")
		if err != nil {
			t.Fatal(err)
		}
		got := poolStrings(t, out)
		if got[0] != "res/a.xml" || got[1] != "Soporte Ñandú Técnico" || got[2] != long {
			t.Fatalf("utf8=%v: %q", u8, got)
		}
		if !bytes.HasSuffix(out, []byte("PAQUETE-FALSO-QUE-NO-SE-TOCA")) || int(binary.LittleEndian.Uint32(out[4:])) != len(out) {
			t.Fatal("el resto de la tabla cambió o el tamaño quedó mal")
		}
		if _, err := ReplaceString(in, "No está", "x"); err == nil {
			t.Fatal("reemplazó un texto que no estaba")
		}
	}
	if _, err := ReplaceString([]byte("basura"), "a", "b"); err == nil {
		t.Fatal("aceptó un arsc inválido")
	}
}

func fakeAPK(t *testing.T) []byte {
	t.Helper()
	return MinimalAPK()
}

// dataOffset: dónde empiezan los datos de una entrada en el archivo.
func dataOffset(t *testing.T, apk []byte, f *zip.File) int64 {
	t.Helper()
	off, err := f.DataOffset()
	if err != nil {
		t.Fatal(err)
	}
	return off
}

func TestRebrand(t *testing.T) {
	src := fakeAPK(t)
	icon := []byte("\x89PNG\r\n\x1a\nnuevo")
	out, err := Rebrand(src, "Soporte Acme", icon)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(out), int64(len(out)))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]*zip.File{}
	for _, f := range zr.File {
		files[f.Name] = f
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := bytes.NewBuffer(nil).ReadFrom(r); err != nil { // comprueba el CRC
			t.Fatalf("%s: %v", f.Name, err)
		}
	}
	if files["META-INF/CERT.SF"] != nil || files["META-INF/okhttp.kotlin_module"] == nil || files["classes.dex"] == nil {
		t.Fatalf("entradas: %v", files)
	}
	arsc, _ := readAll(files["resources.arsc"])
	if got := poolStrings(t, arsc); got[1] != "Soporte Acme" {
		t.Fatal(got)
	}
	if ic, _ := readAll(files["res/mipmap-xxxhdpi-v4/ic_launcher.png"]); !bytes.Equal(ic, icon) {
		t.Fatal("ícono")
	}
	for _, n := range []string{"resources.arsc", "res/mipmap-xxxhdpi-v4/ic_launcher.png", "META-INF/okhttp.kotlin_module"} {
		if files[n].Method != zip.Store || dataOffset(t, out, files[n])%4 != 0 {
			t.Fatalf("%s sin alinear o comprimido", n)
		}
	}
	// Sin ícono propio queda el de siempre.
	if _, err := Rebrand(src, "Acme", nil); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", strings.Repeat("a", 41), "con\ncontrol"} {
		if _, err := Rebrand(src, bad, nil); err == nil {
			t.Fatalf("aceptó el nombre %q", bad)
		}
	}
	if _, err := Rebrand(src, "Acme", []byte("GIF89a")); err == nil {
		t.Fatal("aceptó un ícono que no es PNG")
	}
}

// verifyV2 es un verificador mínimo del esquema v2 (el de Android es apksigner).
func verifyV2(t *testing.T, apk []byte) *ecdsa.PublicKey {
	t.Helper()
	le := binary.LittleEndian
	eocd, err := findEOCD(apk)
	if err != nil {
		t.Fatal(err)
	}
	cdOff := int(le.Uint32(apk[eocd+16:]))
	if string(apk[cdOff-16:cdOff]) != sigBlockMagic {
		t.Fatal("sin bloque de firma")
	}
	size := int(le.Uint64(apk[cdOff-24:]))
	start := cdOff - size - 8
	if int(le.Uint64(apk[start:])) != size {
		t.Fatal("tamaños del bloque distintos")
	}
	p := start + 8
	pairLen := int(le.Uint64(apk[p:]))
	if le.Uint32(apk[p+8:]) != v2BlockID {
		t.Fatal("sin firma v2")
	}
	val := apk[p+12 : p+8+pairLen]
	rd := func(b []byte) ([]byte, []byte) { n := le.Uint32(b); return b[4 : 4+n], b[4+n:] }
	signers, _ := rd(val)
	signer, _ := rd(signers)
	signedData, rest := rd(signer)
	sigs, rest := rd(rest)
	pubDER, _ := rd(rest)
	sig1, _ := rd(sigs)
	if le.Uint32(sig1) != algECDSASHA256 {
		t.Fatal("algoritmo")
	}
	sig, _ := rd(sig1[4:])
	pk, err := x509.ParsePKIXPublicKey(pubDER)
	if err != nil {
		t.Fatal(err)
	}
	pub := pk.(*ecdsa.PublicKey)
	h := sha256.Sum256(signedData)
	if !ecdsa.VerifyASN1(pub, h[:], sig) {
		t.Fatal("firma inválida")
	}
	digests, _ := rd(signedData)
	d1, _ := rd(digests)
	got, _ := rd(d1[4:])
	// El resumen se calcula con el APK como si no tuviera el bloque.
	orig := append(append([]byte{}, apk[:start]...), apk[cdOff:]...)
	oe := eocd - (cdOff - start)
	le.PutUint32(orig[oe+16:], uint32(start))
	if want := contentDigest(orig[:start], orig[start:oe], orig[oe:]); !bytes.Equal(got, want) {
		t.Fatal("resumen distinto")
	}
	return pub
}

func TestSign(t *testing.T) {
	key, cert, err := NewKey("Soporte Acme")
	if err != nil {
		t.Fatal(err)
	}
	unsigned, err := Rebrand(fakeAPK(t), "Soporte Acme", nil)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(unsigned, key, cert)
	if err != nil {
		t.Fatal(err)
	}
	if pub := verifyV2(t, signed); !pub.Equal(&key.PublicKey) {
		t.Fatal("clave pública")
	}
	// Sigue siendo un zip válido.
	if _, err := zip.NewReader(bytes.NewReader(signed), int64(len(signed))); err != nil {
		t.Fatal(err)
	}
	if _, err := Sign(signed, key, cert); err == nil {
		t.Fatal("firmó dos veces")
	}
	// El APK genérico ya firmado (como el del laboratorio): Rebrand descarta la firma vieja.
	generic, err := Sign(fakeAPK(t), key, cert)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Rebrand(generic, "Otra", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Sign(again, key, cert); err != nil {
		t.Fatal(err)
	}
}

// Con el APK real (android/build-android.sh): OC_TEST_APK=ruta y OC_TEST_APK_OUT=salida.
// La salida se verifica aparte con apksigner.
func TestRealAPK(t *testing.T) {
	in := os.Getenv("OC_TEST_APK")
	if in == "" {
		t.Skip("define OC_TEST_APK")
	}
	src, err := os.ReadFile(in)
	if err != nil {
		t.Fatal(err)
	}
	icon, err := os.ReadFile(os.Getenv("OC_TEST_ICON"))
	if err != nil {
		icon = nil
	}
	key, cert, _ := NewKey("Soporte de prueba")
	un, err := Rebrand(src, "Soporte Ñandú", icon)
	if err != nil {
		t.Fatal(err)
	}
	signed, err := Sign(un, key, cert)
	if err != nil {
		t.Fatal(err)
	}
	verifyV2(t, signed)
	if out := os.Getenv("OC_TEST_APK_OUT"); out != "" {
		if err := os.WriteFile(out, signed, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
