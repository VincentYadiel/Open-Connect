// Comando server: API, relay y web del sistema de soporte remoto.
//
//	server [serve]                                  arranca el servidor (migra al iniciar)
//	server migrate                                  aplica las migraciones y sale
//	server admin create-operator --username NOMBRE  crea un operador (pide la contraseña)
//	server admin reset-totp --username NOMBRE       genera un secreto TOTP nuevo
//	server admin set-name --username NOMBRE --name "Nombre Visible"  nombre que ve el cliente
//	server admin set-role --username NOMBRE --role admin|technician  rol en la consola
//	server admin clear-console-networks              vacía la lista de redes de la consola (emergencia)
//	server admin backup --out ARCHIVO                hace un respaldo cifrado (contraseña: OC_BACKUP_PASSWORD o se pide)
//	server admin restore --file ARCHIVO [--secrets-dir DIR]  restaura un respaldo (con el servidor detenido);
//	                                                 --secrets-dir deja ahí las claves del respaldo (otro servidor)
//	server healthcheck                              consulta /healthz local (para Docker)
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"

	"soporte/server/internal/app"
	"soporte/server/internal/audit"
	"soporte/server/internal/auth"
	"soporte/server/internal/backup"
	"soporte/server/internal/clock"
	"soporte/server/internal/config"
	"soporte/server/internal/db"
	"soporte/server/internal/httpapi"
	"soporte/server/internal/logging"
	"soporte/server/internal/notify"
	"soporte/server/internal/presence"
	"soporte/server/internal/ratelimit"
	"soporte/server/internal/relay"
	"soporte/server/internal/store"
	"soporte/server/internal/terminal"
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "migrate":
		err = migrate()
	case "admin":
		err = admin(os.Args[2:])
	case "healthcheck":
		err = healthcheck()
	default:
		err = fmt.Errorf("comando desconocido %q (serve, migrate, admin, healthcheck)", cmd)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func openDB(ctx context.Context, dsn, password string) (*store.Store, func(), error) {
	dsn, err := db.WithPassword(dsn, password)
	if err != nil {
		return nil, nil, err
	}
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		return nil, nil, err
	}
	if err := db.Migrate(ctx, pool); err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("migraciones: %w", err)
	}
	return store.New(pool), pool.Close, nil
}

func serve() error {
	log := logging.New(os.Stdout, slog.LevelInfo)
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	st, closeDB, err := openDB(ctx, cfg.DatabaseURL, cfg.DBPassword)
	if err != nil {
		return err
	}
	defer closeDB()

	clk := clock.Real{}
	svc := &app.Service{
		Store: st, Clock: clk, Cfg: cfg, Log: log,
		Audit:             &audit.DB{W: st, Log: log},
		PublicIPLimit:     ratelimit.New(cfg.RedeemFailsPerIP, cfg.RedeemIPWindow, clk),
		PublicGlobalLimit: ratelimit.New(cfg.RedeemFailsGlobal, cfg.RedeemGlobalWindow, clk),
	}
	rcfg := relay.DefaultConfig()
	rcfg.MaxVideoBytes, rcfg.MaxControlBytes = cfg.MaxVideoFrameBytes, cfg.MaxControlFrameBytes
	svc.Relay = relay.New(rcfg, app.RelayEvents{S: svc}, log)
	svc.Sender = notify.NewSender(cfg.WebhookAllowPrivate, 15*time.Second)
	svc.Presence = presence.New(presence.DefaultConfig(cfg.PublicHost), app.PresenceBackend{S: svc}, log)
	svc.Terminals = terminal.New(terminal.DefaultConfig(), app.TerminalEvents{S: svc}, log)

	loginLimits := app.LoginLimits{
		PerIP:   ratelimit.New(cfg.LoginFailsPerIP, cfg.LoginWindow, clk),
		PerUser: ratelimit.New(cfg.LoginFailsPerUser, cfg.LoginWindow, clk),
	}

	// El relay vive en memoria: lo que quedó conectado antes de reiniciar ya no existe.
	if ids, err := st.EndOrphaned(ctx, clk.Now()); err != nil {
		return err
	} else if len(ids) > 0 {
		log.Warn("sesiones terminadas por reinicio", "count", len(ids))
	}

	go janitor(ctx, log, st, clk, cfg, svc.PublicIPLimit, svc.PublicGlobalLimit, loginLimits.PerIP, loginLimits.PerUser)
	go svc.BackupScheduler(ctx)
	// Después de restaurar un respaldo desde la consola, el servidor sale con un código
	// de error: Docker (restart: unless-stopped) o systemd (Restart=on-failure) lo
	// vuelven a arrancar con la base nueva y nada viejo en memoria.
	svc.AfterRestore = func() {
		go func() {
			time.Sleep(time.Second)
			log.Warn("respaldo restaurado: reiniciando")
			os.Exit(3)
		}()
	}

	api := httpapi.New(cfg, log, httpapi.Deps{Service: svc, LoginLimits: loginLimits})
	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	errc := make(chan error, 1)
	go func() {
		log.Info("escuchando", "addr", cfg.ListenAddr, "public_host", cfg.PublicHost, "console_host", cfg.ConsoleHost)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		log.Info("apagando")
	}
	// Las conexiones WebSocket están secuestradas (hijacked): Shutdown no las cierra.
	svc.Relay.Shutdown()
	svc.Presence.Shutdown()
	svc.Terminals.Shutdown()
	shCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shCtx)
}

// janitor vence códigos y tickets, purga datos viejos y limpia los limitadores.
func janitor(ctx context.Context, log *slog.Logger, st *store.Store, clk clock.Clock, cfg *config.Config, lims ...*ratelimit.Limiter) {
	minute := time.NewTicker(time.Minute)
	defer minute.Stop()
	lastPurge := time.Time{}
	for {
		select {
		case <-ctx.Done():
			return
		case <-minute.C:
		}
		now := clk.Now()
		if n, err := st.ExpireStale(ctx, now); err != nil {
			log.Error("vencer sesiones", "err", err)
		} else if n > 0 {
			log.Info("sesiones vencidas", "count", n)
		}
		for _, l := range lims {
			l.Prune()
		}
		if now.Sub(lastPurge) >= time.Hour {
			lastPurge = now
			if n, err := st.Purge(ctx, now, cfg.AuditRetention); err != nil {
				log.Error("purga", "err", err)
			} else if n > 0 {
				log.Info("purga", "rows", n)
			}
		}
	}
}

func migrate() error {
	dsn, pw, _, err := config.LoadDBOnly(os.Getenv)
	if err != nil {
		return err
	}
	_, closeDB, err := openDB(context.Background(), dsn, pw)
	if err != nil {
		return err
	}
	closeDB()
	fmt.Println("migraciones aplicadas")
	return nil
}

func admin(args []string) error {
	if len(args) == 0 {
		return errors.New("uso: server admin create-operator|reset-password|reset-totp|set-name|set-role --username NOMBRE [--name \"Nombre Visible\"] [--role admin|technician]")
	}
	sub := args[0]
	if sub == "clear-console-networks" {
		return clearConsoleNetworks()
	}
	if sub == "backup" || sub == "restore" {
		return backupCLI(sub, args[1:])
	}
	fs := flag.NewFlagSet("admin "+sub, flag.ContinueOnError)
	username := fs.String("username", "", "nombre del operador (a-z 0-9 . _ -)")
	display := fs.String("name", "", "nombre que ve el cliente en la barra (opcional, 1-40 caracteres)")
	role := fs.String("role", store.RoleAdmin, "rol en la consola: admin o technician")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if *username == "" {
		return errors.New("falta --username")
	}
	dsn, pw, totpKey, err := config.LoadDBOnly(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, closeDB, err := openDB(ctx, dsn, pw)
	if err != nil {
		return err
	}
	defer closeDB()

	var uri, secret string
	switch sub {
	case "reset-password":
		cu, err := app.ResetUserCLI(ctx, st, *username, auth.DefaultParams, time.Now())
		if err != nil {
			return err
		}
		fmt.Printf("Acceso de %q restablecido: se cerraron sus sesiones y se borró su segundo factor.\n\n", cu.Username)
		fmt.Println("Contraseña temporal (no se vuelve a mostrar):")
		fmt.Println("  ", cu.TempPassword)
		fmt.Printf("\nVale hasta %s. Al entrar con ella, la consola pide una contraseña nueva y\n", cu.TempUntil.Local().Format("2006-01-02 15:04"))
		fmt.Println("vuelve a configurar el TOTP.")
		return nil
	case "create-operator":
		password, err := readPassword()
		if err != nil {
			return err
		}
		if *display != "" && !app.ValidDisplayName(*display) {
			return errors.New("--name inválido: 1-40 caracteres, sin < ni >")
		}
		uri, secret, err = app.CreateOperator(ctx, st, totpKey, *username, password, *role, auth.DefaultParams)
		if err != nil {
			return err
		}
		if *display != "" {
			if err := app.SetDisplayName(ctx, st, *username, *display); err != nil {
				return err
			}
		}
		fmt.Printf("Operador %q creado (rol %s).\n", *username, *role)
	case "reset-totp":
		uri, secret, err = app.ResetTOTP(ctx, st, totpKey, *username)
		if err != nil {
			return err
		}
		fmt.Printf("Secreto TOTP de %q reemplazado.\n", *username)
	case "set-role":
		if err := app.SetRole(ctx, st, *username, *role); err != nil {
			return err
		}
		fmt.Printf("Rol de %q: %s\n", *username, *role)
		return nil
	case "set-name":
		if err := app.SetDisplayName(ctx, st, *username, *display); err != nil {
			return err
		}
		fmt.Printf("Nombre visible de %q: %q\n", *username, *display)
		return nil
	default:
		return fmt.Errorf("subcomando desconocido %q", sub)
	}
	fmt.Println()
	fmt.Println("Agrega la cuenta en tu app de autenticación (no se vuelve a mostrar):")
	fmt.Println("  URI:     ", uri)
	fmt.Println("  Secreto: ", secret)
	fmt.Println()
	fmt.Println("Para un QR en la terminal:  qrencode -t ansiutf8 '<URI>'")
	return nil
}

// clearConsoleNetworks vacía la lista de redes del panel Seguridad (si alguien quedó
// afuera). CONSOLE_ALLOWED_CIDRS, si está puesta, sigue valiendo.
func clearConsoleNetworks() error {
	dsn, pw, _, err := config.LoadDBOnly(os.Getenv)
	if err != nil {
		return err
	}
	ctx := context.Background()
	st, closeDB, err := openDB(ctx, dsn, pw)
	if err != nil {
		return err
	}
	defer closeDB()
	if err := app.ClearConsoleNetworks(ctx, st, time.Now()); err != nil {
		return err
	}
	fmt.Println("Lista de redes de la consola vaciada: se aplica en unos segundos.")
	if os.Getenv("CONSOLE_ALLOWED_CIDRS") != "" {
		fmt.Println("Ojo: CONSOLE_ALLOWED_CIDRS del servidor sigue limitando la consola.")
	}
	return nil
}

// readPassword lee la contraseña de la terminal (sin eco, dos veces) o, si stdin no
// es una terminal, de la primera línea de stdin.
func readPassword() (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", err
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	fmt.Fprint(os.Stderr, "Contraseña (mínimo 12 caracteres): ")
	a, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	fmt.Fprint(os.Stderr, "Repite la contraseña: ")
	b, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	if err != nil {
		return "", err
	}
	if string(a) != string(b) {
		return "", errors.New("las contraseñas no coinciden")
	}
	return string(a), nil
}

func healthcheck() error {
	addr := os.Getenv("LISTEN_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if addr[0] == ':' {
		addr = "127.0.0.1" + addr
	}
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("estado %d", resp.StatusCode)
	}
	return nil
}

// backupPassword: OC_BACKUP_PASSWORD o, si no está, se pide.
func backupPassword() (string, error) {
	if p := os.Getenv("OC_BACKUP_PASSWORD"); p != "" {
		return p, nil
	}
	fmt.Fprintln(os.Stderr, "Contraseña de los respaldos:")
	return readPassword()
}

// backupCLI: «admin backup» y «admin restore».
func backupCLI(sub string, args []string) error {
	fs := flag.NewFlagSet("admin "+sub, flag.ContinueOnError)
	out := fs.String("out", "", "archivo de salida (backup)")
	file := fs.String("file", "", "respaldo .ocbak (restore)")
	secretsDir := fs.String("secrets-dir", "", "carpeta donde dejar las claves del respaldo (restore)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx := context.Background()
	if sub == "backup" {
		if *out == "" {
			return errors.New("falta --out")
		}
		cfg, err := config.Load()
		if err != nil {
			return err
		}
		pw, err := backupPassword()
		if err != nil {
			return err
		}
		st, closeDB, err := openDB(ctx, cfg.DatabaseURL, cfg.DBPassword)
		if err != nil {
			return err
		}
		defer closeDB()
		svc := &app.Service{Store: st, Clock: clock.Real{}, Cfg: cfg}
		data, err := svc.MakeBackup(ctx, pw)
		if err != nil {
			return err
		}
		if err := os.WriteFile(*out, data, 0o600); err != nil {
			return err
		}
		fmt.Printf("Respaldo guardado en %s (%d bytes).\n", *out, len(data))
		return nil
	}

	if *file == "" {
		return errors.New("falta --file")
	}
	raw, err := os.ReadFile(*file)
	if err != nil {
		return err
	}
	pw, err := backupPassword()
	if err != nil {
		return err
	}
	files, created, err := backup.Decrypt(raw, pw)
	if err != nil {
		return err
	}
	m, sec, err := backup.Read(files)
	if err != nil {
		return err
	}
	dsn, dbpw, totpKey, err := config.LoadDBOnly(os.Getenv)
	if err != nil {
		return err
	}
	same := bytes.Equal(sec.TOTPEncKey, totpKey)
	if !same && *secretsDir == "" {
		return errors.New("este respaldo es de otro servidor (otras claves): agrega --secrets-dir con la carpeta de los secretos " +
			"para dejar las suyas (si no, sus datos cifrados y las PCs instaladas no sirven)")
	}
	dsn, err = db.WithPassword(dsn, dbpw)
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		return err
	}
	defer pool.Close()
	fmt.Printf("Restaurando el respaldo del %s (esquema %d, servidor %s)…\n", created.Local().Format("2006-01-02 15:04"),
		m.SchemaVersion, m.AppVersion)
	if err := backup.Restore(ctx, pool, files); err != nil {
		return err
	}
	if *secretsDir != "" && !same {
		enc := func(b []byte) []byte { return []byte(base64.StdEncoding.EncodeToString(b) + "\n") }
		write := map[string][]byte{"pepper": enc(sec.Pepper), "totp_enc_key": enc(sec.TOTPEncKey)}
		if len(sec.UpdateSigningKey) > 0 {
			write["update_signing_key"] = enc(sec.UpdateSigningKey)
		}
		for name, v := range write {
			p := filepath.Join(*secretsDir, name)
			if err := os.WriteFile(p, v, 0o600); err != nil {
				return fmt.Errorf("escribir %s: %w (la base ya quedó restaurada: copia la clave a mano)", p, err)
			}
		}
		fmt.Println("Claves del respaldo guardadas en", *secretsDir)
	}
	fmt.Println("Listo. Arranca (o reinicia) el servidor.")
	return nil
}
