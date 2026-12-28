package macapp

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"io/fs"
	"testing"
)

func pack(t *testing.T, files map[string]fs.FileMode) *zip.Reader {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for n, m := range files {
		h := &zip.FileHeader{Name: n, Method: zip.Deflate}
		h.SetMode(m)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("contenido de " + n))
	}
	_ = zw.Close()
	r, err := zip.NewReader(bytes.NewReader(b.Bytes()), int64(b.Len()))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func TestWrite(t *testing.T) {
	src := pack(t, map[string]fs.FileMode{
		"Open Connect.app/Contents/MacOS/OpenConnect": 0o755,
		"Open Connect.app/Contents/Info.plist":        0o644,
		"Open Connect.app/" + DataPath:                0o644, // de una app ya personalizada
		"__MACOSX/Open Connect.app/._x":               0o644,
	})
	var out bytes.Buffer
	if err := Write(&out, src, "Soporte Ñandú", []byte("datos")); err != nil {
		t.Fatal(err)
	}
	r, err := zip.NewReader(bytes.NewReader(out.Bytes()), int64(out.Len()))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range r.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc) // comprueba también el CRC
		if err != nil {
			t.Fatal(err)
		}
		got[f.Name] = string(b)
		if f.Name == "Soporte Ñandú.app/Contents/MacOS/OpenConnect" && f.Mode() != 0o755 {
			t.Fatalf("permisos %v", f.Mode())
		}
	}
	if len(got) != 3 || got["Soporte Ñandú.app/"+DataPath] != "datos" ||
		got["Soporte Ñandú.app/Contents/Info.plist"] != "contenido de Open Connect.app/Contents/Info.plist" {
		t.Fatalf("%v", got)
	}
}

func TestWriteRejects(t *testing.T) {
	for name, files := range map[string]map[string]fs.FileMode{
		"sin app":        {"otro/x": 0o755},
		"sin ejecutable": {"A.app/Contents/MacOS/x": 0o644},
	} {
		if err := Write(io.Discard, pack(t, files), "x", nil); !errors.Is(err, ErrBadApp) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestFolderName(t *testing.T) {
	for in, want := range map[string]string{
		"Soporte Acme": "Soporte Acme.app", "../a/b:c": "abc.app", "": "Open Connect.app", " .x\n": "x.app",
	} {
		if got := FolderName(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}
