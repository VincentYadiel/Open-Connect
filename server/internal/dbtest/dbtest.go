// Package dbtest da a las pruebas de integración una base de datos Postgres limpia.
//
// Usa TEST_DATABASE_URL si está definida. Si no, arranca un contenedor
// postgres temporal con `docker run` (uno por paquete de pruebas) y lo borra al final.
// Si no hay Docker, las pruebas se saltan, salvo con REQUIRE_DB=1.
package dbtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"soporte/server/internal/db"
)

const image = "postgres:17-alpine"

var (
	once      sync.Once
	adminURL  string
	setupErr  error
	container string
)

// Main se llama desde TestMain: arranca el contenedor si hace falta, corre las
// pruebas y lo borra.
func Main(m interface{ Run() int }) {
	code := m.Run()
	if container != "" {
		_ = exec.Command("docker", "rm", "-f", container).Run()
	}
	os.Exit(code)
}

func setup() {
	if u := os.Getenv("TEST_DATABASE_URL"); u != "" {
		adminURL = u
		return
	}
	if _, err := exec.LookPath("docker"); err != nil {
		setupErr = fmt.Errorf("docker no disponible y TEST_DATABASE_URL vacía")
		return
	}
	pw := randHex(12)
	out, err := exec.Command("docker", "run", "-d", "--rm",
		"-e", "POSTGRES_PASSWORD="+pw,
		"-e", "POSTGRES_USER=test",
		"-p", "127.0.0.1::5432",
		"--tmpfs", "/var/lib/postgresql/data",
		image).Output() // solo stdout: el progreso de `pull` va a stderr
	if err != nil {
		setupErr = fmt.Errorf("docker run: %v", err)
		return
	}
	lines := strings.Fields(strings.TrimSpace(string(out)))
	if len(lines) == 0 {
		setupErr = fmt.Errorf("docker run no devolvió el id del contenedor")
		return
	}
	container = lines[len(lines)-1]
	portOut, err := exec.Command("docker", "port", container, "5432/tcp").Output()
	if err != nil {
		setupErr = fmt.Errorf("docker port: %v", err)
		return
	}
	hostPort := strings.TrimSpace(strings.Split(string(portOut), "\n")[0])
	adminURL = fmt.Sprintf("postgres://test:%s@%s/postgres?sslmode=disable", pw, hostPort)

	// Postgres reinicia una vez durante la inicialización: esperar a que acepte
	// conexiones de forma estable.
	deadline := time.Now().Add(60 * time.Second)
	ok := 0
	for time.Now().Before(deadline) && ok < 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		c, err := pgx.Connect(ctx, adminURL)
		if err == nil {
			err = c.Ping(ctx)
			c.Close(ctx)
		}
		cancel()
		if err == nil {
			ok++
		} else {
			ok = 0
		}
		time.Sleep(300 * time.Millisecond)
	}
	if ok < 3 {
		setupErr = fmt.Errorf("postgres no arrancó a tiempo")
	}
}

// New crea una base de datos nueva y vacía para la prueba, la migra y devuelve un pool.
func New(t testing.TB) *pgxpool.Pool {
	t.Helper()
	pool, _ := NewWithURL(t, true)
	return pool
}

// NewWithURL es como New pero también devuelve la URL; migrate=false deja la base vacía.
func NewWithURL(t testing.TB, migrate bool) (*pgxpool.Pool, string) {
	t.Helper()
	once.Do(setup)
	if setupErr != nil {
		if os.Getenv("REQUIRE_DB") == "1" {
			t.Fatalf("base de datos de pruebas: %v", setupErr)
		}
		t.Skipf("se salta la prueba de integración: %v", setupErr)
	}
	ctx := context.Background()
	name := "t_" + randHex(8)
	admin, err := pgx.Connect(ctx, adminURL)
	if err != nil {
		t.Fatalf("conectar admin: %v", err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("create database: %v", err)
	}
	admin.Close(ctx)

	u, _ := url.Parse(adminURL)
	u.Path = "/" + name
	dsn := u.String()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		c, err := pgx.Connect(context.Background(), adminURL)
		if err == nil {
			_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
			c.Close(context.Background())
		}
	})
	if migrate {
		if err := db.Migrate(ctx, pool); err != nil {
			t.Fatalf("migrar: %v", err)
		}
	}
	return pool, dsn
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
