package backup

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

// roundTrip sube, lista, baja y borra dos respaldos en el destino.
func roundTrip(t *testing.T, d Dest) {
	t.Helper()
	ctx := context.Background()
	a, b := FileName(time.Date(2026, 12, 20, 3, 0, 0, 0, time.UTC)), FileName(time.Date(2026, 12, 21, 3, 0, 0, 0, time.UTC))
	data := bytes.Repeat([]byte("respaldo "), 50000)
	for _, n := range []string{a, b} {
		if err := d.Put(ctx, n, data); err != nil {
			t.Fatalf("subir %s: %v", n, err)
		}
	}
	list, err := d.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) < 2 || list[0].Name != b || list[0].Size != int64(len(data)) {
		t.Fatalf("lista: %+v", list)
	}
	got, err := d.Get(ctx, a)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("bajar: %v", err)
	}
	if _, err := d.Get(ctx, "../etc/passwd"); err == nil {
		t.Fatal("leyó un nombre que no es de respaldo")
	}
	for _, n := range []string{a, b} {
		if err := d.Delete(ctx, n); err != nil {
			t.Fatalf("borrar: %v", err)
		}
	}
	if list, _ := d.List(ctx); len(list) != 0 {
		t.Fatalf("quedaron: %+v", list)
	}
}

func TestLocalDest(t *testing.T) {
	d, err := Open(context.Background(), Config{Kind: KindLocal}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	roundTrip(t, d)
	if _, err := Open(context.Background(), Config{Kind: KindLocal}, ""); err == nil {
		t.Fatal("abrió la carpeta local sin BACKUP_DIR")
	}
}

func TestConfigValidate(t *testing.T) {
	for _, c := range []Config{
		{Kind: "x"},
		{Kind: KindSFTP, Host: "a b", User: "u"},
		{Kind: KindFTP, Host: "ftp.ejemplo.com"},
		{Kind: KindSMB, Host: "nas", Share: ""},
		{Kind: KindS3, Endpoint: "ftp://x", Bucket: "b", AccessKey: "k", Region: "r"},
		{Kind: KindSFTP, Host: "h", User: "u", Dir: "../.."},
	} {
		if c.Validate() == nil {
			t.Fatalf("aceptó %+v", c)
		}
	}
	if !ValidName(FileName(time.Now())) || ValidName("openconnect-1.ocbak") || ValidName("x/openconnect-20261221-030000.ocbak") {
		t.Fatal("nombres")
	}
}

// Con servidores de verdad (e2e/backup/run.sh).
func TestDestinations(t *testing.T) {
	if os.Getenv("OC_TEST_DESTS") == "" {
		t.Skip("corre e2e/backup/run.sh")
	}
	ctx := context.Background()
	t.Run("sftp", func(t *testing.T) {
		c := Config{Kind: KindSFTP, Host: "127.0.0.1", Port: 2222, User: "prueba", Password: "clave-de-prueba", Dir: "respaldos/oc"}
		// Sin la clave confirmada: no se conecta y la muestra.
		_, err := Open(ctx, c, "")
		var hk *ErrHostKey
		if !errors.As(err, &hk) || hk.Fingerprint == "" {
			t.Fatalf("clave sin confirmar: %v", err)
		}
		c.HostKey = hk.Fingerprint
		d, err := Open(ctx, c, "")
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		roundTrip(t, d)
		c.Password = "otra"
		if _, err := Open(ctx, c, ""); err == nil {
			t.Fatal("entró con otra contraseña")
		}
	})
	t.Run("ftp", func(t *testing.T) {
		d, err := Open(ctx, Config{Kind: KindFTP, Host: "127.0.0.1", Port: 2121, User: "prueba", Password: "clave-de-prueba", Dir: "ftp/oc"}, "")
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		roundTrip(t, d)
	})
	t.Run("smb", func(t *testing.T) {
		d, err := Open(ctx, Config{Kind: KindSMB, Host: "127.0.0.1", Port: 4445, User: "prueba", Password: "clave-de-prueba",
			Share: "respaldos", Dir: "oc/servidor"}, "")
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		roundTrip(t, d)
	})
	t.Run("s3", func(t *testing.T) {
		c := Config{Kind: KindS3, Endpoint: "http://127.0.0.1:9000", Region: "us-east-1", Bucket: "respaldos",
			Prefix: "oc/servidor", AccessKey: "prueba", SecretKey: "clave-de-prueba", PathStyle: true}
		s := newS3(c)
		r, err := s.request(ctx, "PUT", "", nil, nil) // crear el bucket
		if err != nil {
			t.Fatal(err)
		}
		r.Body.Close()
		roundTrip(t, s)
		c.SecretKey = "otra"
		if _, err := newS3(c).List(ctx); err == nil {
			t.Fatal("S3 aceptó una firma con otra clave")
		}
	})
}
