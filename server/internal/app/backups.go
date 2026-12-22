package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/backup"
	"soporte/server/internal/store"
)

// Errores de los respaldos.
var (
	ErrBackupNotConfigured = errors.New("los respaldos no están configurados")
	ErrBackupRunning       = errors.New("ya se está haciendo un respaldo")
	ErrBackupOtherServer   = errors.New("el respaldo es de otro servidor (otras claves): restáuralo con el comando del servidor")
	ErrBackupBadConfig     = errors.New("configuración de respaldos inválida")
)

const (
	backupConfigKey = "backup_config"
	backupStateKey  = "backup_state"
)

var backupAAD = []byte("backup-config")

// BackupSettings es la configuración de los respaldos tal como la ve la consola: sin
// contraseñas (solo si están puestas).
type BackupSettings struct {
	Enabled bool          `json:"enabled"`
	Hour    int           `json:"hour"` // hora UTC del respaldo diario (0-23)
	Keep    int           `json:"keep"` // cuántos se guardan en el destino
	Dest    backup.Config `json:"dest"`
	// Contraseñas puestas (no se devuelven nunca).
	HasPassword     bool `json:"has_password"`      // la del cifrado de los respaldos
	HasDestPassword bool `json:"has_dest_password"` // la del destino (o la clave secreta de S3)
	// LocalDir: el servidor tiene carpeta propia para respaldos (BACKUP_DIR).
	LocalDir bool `json:"local_dir"`
	// Configured: ya se guardó una configuración (hay destino).
	Configured bool         `json:"configured"`
	State      *BackupState `json:"state,omitempty"`
}

// BackupState es el resultado del último respaldo.
type BackupState struct {
	LastRun   time.Time `json:"last_run"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
	Name      string    `json:"name,omitempty"`
	Size      int64     `json:"size,omitempty"`
	ByWhom    string    `json:"by,omitempty"`
	Automatic bool      `json:"automatic,omitempty"`
}

// BackupUpdate es lo que manda la consola: las contraseñas vacías no cambian.
type BackupUpdate struct {
	Enabled        bool          `json:"enabled"`
	Hour           int           `json:"hour"`
	Keep           int           `json:"keep"`
	Dest           backup.Config `json:"dest"`
	Password       string        `json:"password,omitempty"`         // cifrado de los respaldos
	ClearDestCreds bool          `json:"clear_dest_creds,omitempty"` // borrar la contraseña del destino
}

type backupSecrets struct {
	Password     string `json:"password"`
	DestPassword string `json:"dest_password"`
	SecretKey    string `json:"secret_key"`
}

type storedBackup struct {
	Enabled bool          `json:"enabled"`
	Hour    int           `json:"hour"`
	Keep    int           `json:"keep"`
	Dest    backup.Config `json:"dest"` // sin Password ni SecretKey
	Sealed  []byte        `json:"sealed"`
}

type backupRuntime struct {
	mu      sync.Mutex // un respaldo (o una restauración) a la vez
	running bool
}

func (s *Service) loadBackup(ctx context.Context) (*storedBackup, *backupSecrets, error) {
	raw, err := s.Store.Setting(ctx, backupConfigKey)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil, ErrBackupNotConfigured
	}
	if err != nil {
		return nil, nil, err
	}
	var st storedBackup
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, nil, err
	}
	var sec backupSecrets
	if len(st.Sealed) > 0 {
		pt, err := auth.Open(s.Cfg.TOTPEncKey, st.Sealed, backupAAD)
		if err != nil {
			return nil, nil, errors.New("no se pudieron descifrar las contraseñas de los respaldos (¿cambió TOTP_ENC_KEY?)")
		}
		if err := json.Unmarshal(pt, &sec); err != nil {
			return nil, nil, err
		}
	}
	return &st, &sec, nil
}

func (s *Service) backupState(ctx context.Context) *BackupState {
	raw, err := s.Store.Setting(ctx, backupStateKey)
	if err != nil {
		return nil
	}
	var st BackupState
	if json.Unmarshal(raw, &st) != nil {
		return nil
	}
	return &st
}

// GetBackupSettings devuelve la configuración (sin contraseñas) y el último resultado.
func (s *Service) GetBackupSettings(ctx context.Context) (*BackupSettings, error) {
	out := &BackupSettings{Hour: 3, Keep: 14, Dest: backup.Config{Kind: backup.KindLocal}, LocalDir: s.Cfg.BackupDir != ""}
	st, sec, err := s.loadBackup(ctx)
	if err != nil && !errors.Is(err, ErrBackupNotConfigured) {
		return nil, err
	}
	if st != nil {
		out.Configured = true
		out.Enabled, out.Hour, out.Keep, out.Dest = st.Enabled, st.Hour, st.Keep, st.Dest
		out.HasPassword = sec.Password != ""
		out.HasDestPassword = sec.DestPassword != "" || sec.SecretKey != ""
	}
	out.State = s.backupState(ctx)
	return out, nil
}

// mergeBackup arma la configuración completa (con secretos) a partir de lo que manda la
// consola y lo guardado.
func (s *Service) mergeBackup(ctx context.Context, in BackupUpdate) (*storedBackup, *backupSecrets, error) {
	if in.Hour < 0 || in.Hour > 23 || in.Keep < 1 || in.Keep > 365 {
		return nil, nil, fmt.Errorf("%w: hora 0-23 y entre 1 y 365 respaldos", ErrBackupBadConfig)
	}
	_, old, err := s.loadBackup(ctx)
	if err != nil && !errors.Is(err, ErrBackupNotConfigured) {
		return nil, nil, err
	}
	sec := backupSecrets{}
	if old != nil {
		sec = *old
	}
	if in.Password != "" {
		if len(in.Password) < backup.MinPassword {
			return nil, nil, fmt.Errorf("%w: la contraseña de los respaldos tiene que tener %d caracteres o más", ErrBackupBadConfig, backup.MinPassword)
		}
		sec.Password = in.Password
	}
	if in.Dest.Password != "" {
		sec.DestPassword = in.Dest.Password
	}
	if in.Dest.SecretKey != "" {
		sec.SecretKey = in.Dest.SecretKey
	}
	if in.ClearDestCreds {
		sec.DestPassword, sec.SecretKey = "", ""
	}
	d := in.Dest
	d.Password, d.SecretKey = "", ""
	if err := d.Validate(); err != nil {
		return nil, nil, fmt.Errorf("%w: %v", ErrBackupBadConfig, err)
	}
	if d.Kind == backup.KindLocal && s.Cfg.BackupDir == "" {
		return nil, nil, fmt.Errorf("%w: este servidor no tiene carpeta de respaldos", ErrBackupBadConfig)
	}
	return &storedBackup{Enabled: in.Enabled, Hour: in.Hour, Keep: in.Keep, Dest: d}, &sec, nil
}

func withSecrets(d backup.Config, sec *backupSecrets) backup.Config {
	d.Password, d.SecretKey = sec.DestPassword, sec.SecretKey
	return d
}

// SaveBackupSettings guarda la configuración (administradores). Se audita sin secretos.
func (s *Service) SaveBackupSettings(ctx context.Context, op *store.Operator, in BackupUpdate, ip string) error {
	st, sec, err := s.mergeBackup(ctx, in)
	if err != nil {
		return err
	}
	if st.Enabled && sec.Password == "" {
		return fmt.Errorf("%w: falta la contraseña de los respaldos", ErrBackupBadConfig)
	}
	pt, _ := json.Marshal(sec)
	if st.Sealed, err = auth.Seal(s.Cfg.TOTPEncKey, pt, backupAAD); err != nil {
		return err
	}
	raw, _ := json.Marshal(st)
	if err := s.Store.SaveSetting(ctx, backupConfigKey, raw, &op.ID, s.now()); err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "backup_config_updated", Actor: "operator:" + op.Username, OperatorID: &op.ID,
		IP: optIP(ip), Meta: map[string]any{"enabled": st.Enabled, "dest": st.Dest.Kind, "host": st.Dest.Host + st.Dest.Endpoint,
			"hour_utc": st.Hour, "keep": st.Keep}})
	return nil
}

// TestBackupDest se conecta al destino (con lo que manda la consola, sin guardarlo) y
// devuelve cuántos respaldos hay. Con SFTP, la primera vez devuelve la clave del
// servidor para que el administrador la confirme (backup.ErrHostKey).
func (s *Service) TestBackupDest(ctx context.Context, in BackupUpdate) (int, error) {
	st, sec, err := s.mergeBackup(ctx, in)
	if err != nil {
		return 0, err
	}
	d, err := backup.Open(ctx, withSecrets(st.Dest, sec), s.Cfg.BackupDir)
	if err != nil {
		return 0, err
	}
	defer d.Close()
	list, err := d.List(ctx)
	return len(list), err
}

func (s *Service) openDest(ctx context.Context) (backup.Dest, *storedBackup, *backupSecrets, error) {
	st, sec, err := s.loadBackup(ctx)
	if err != nil {
		return nil, nil, nil, err
	}
	d, err := backup.Open(ctx, withSecrets(st.Dest, sec), s.Cfg.BackupDir)
	if err != nil {
		return nil, nil, nil, err
	}
	return d, st, sec, nil
}

// ListBackups lista los respaldos del destino (los nuevos primero).
func (s *Service) ListBackups(ctx context.Context) ([]backup.Entry, error) {
	d, _, _, err := s.openDest(ctx)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.List(ctx)
}

// GetBackup baja un respaldo del destino (cifrado, tal cual).
func (s *Service) GetBackup(ctx context.Context, name string) ([]byte, error) {
	if !backup.ValidName(name) {
		return nil, store.ErrNotFound
	}
	d, _, _, err := s.openDest(ctx)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	return d.Get(ctx, name)
}

func (s *Service) serverSecrets() backup.Secrets {
	return backup.Secrets{Pepper: s.Cfg.Pepper, TOTPEncKey: s.Cfg.TOTPEncKey, UpdateSigningKey: s.Cfg.UpdateSigningKey}
}

// MakeBackup arma un respaldo cifrado con password (también lo usa el comando del servidor).
func (s *Service) MakeBackup(ctx context.Context, password string) ([]byte, error) {
	version := ""
	if m, err := s.LatestAgent(); err == nil {
		version = m.Version
	}
	files, err := backup.Dump(ctx, s.Store.Pool(), version, s.Cfg.PublicHost, s.serverSecrets())
	if err != nil {
		return nil, err
	}
	return backup.Encrypt(files, password, s.now())
}

// RunBackup hace un respaldo, lo sube al destino y borra los que sobran. op nil = el
// automático. Se audita (backup_created o backup_failed, que además avisa por webhook).
func (s *Service) RunBackup(ctx context.Context, op *store.Operator, ip string) (*BackupState, error) {
	rt := &s.backups
	rt.mu.Lock()
	if rt.running {
		rt.mu.Unlock()
		return nil, ErrBackupRunning
	}
	rt.running = true
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		rt.running = false
		rt.mu.Unlock()
	}()

	res := &BackupState{LastRun: s.now(), Automatic: op == nil}
	actor := "system"
	var opID *int64
	if op != nil {
		actor, opID, res.ByWhom = "operator:"+op.Username, &op.ID, op.Name()
	}
	err := func() error {
		st, sec, err := s.loadBackup(ctx)
		if err != nil {
			return err
		}
		if sec.Password == "" {
			return errors.New("falta la contraseña de los respaldos")
		}
		data, err := s.MakeBackup(ctx, sec.Password)
		if err != nil {
			return fmt.Errorf("armar el respaldo: %w", err)
		}
		d, err := backup.Open(ctx, withSecrets(st.Dest, sec), s.Cfg.BackupDir)
		if err != nil {
			return fmt.Errorf("conectar con el destino: %w", err)
		}
		defer d.Close()
		name := backup.FileName(res.LastRun)
		if err := d.Put(ctx, name, data); err != nil {
			return fmt.Errorf("subir el respaldo: %w", err)
		}
		res.Name, res.Size = name, int64(len(data))
		// Retención: se borran los más viejos que pasen de Keep.
		if list, err := d.List(ctx); err == nil && len(list) > st.Keep {
			for _, e := range list[st.Keep:] {
				if err := d.Delete(ctx, e.Name); err != nil && s.Log != nil {
					s.Log.Warn("respaldos: no se pudo borrar uno viejo", "name", e.Name, "err", err)
				}
			}
		}
		return nil
	}()
	res.OK = err == nil
	meta := map[string]any{"automatic": op == nil}
	if err != nil {
		res.Error = truncate(err.Error(), 300)
		meta["error"] = res.Error
		s.audit(ctx, store.AuditEvent{Type: "backup_failed", Actor: actor, OperatorID: opID, IP: optIP(ip), Meta: meta})
	} else {
		meta["name"], meta["size"] = res.Name, res.Size
		s.audit(ctx, store.AuditEvent{Type: "backup_created", Actor: actor, OperatorID: opID, IP: optIP(ip), Meta: meta})
	}
	raw, _ := json.Marshal(res)
	_ = s.Store.SaveSetting(ctx, backupStateKey, raw, opID, s.now())
	return res, err
}

// BackupScheduler hace el respaldo diario a la hora configurada (UTC), hasta que ctx
// se cancele. Si el servidor estaba apagado a esa hora, lo hace al arrancar.
func (s *Service) BackupScheduler(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		s.BackupTick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// BackupTick es una vuelta del programador: hace el respaldo si ya le toca.
func (s *Service) BackupTick(ctx context.Context) {
	st, _, err := s.loadBackup(ctx)
	if err != nil || !st.Enabled {
		return
	}
	now := s.now().UTC()
	due := time.Date(now.Year(), now.Month(), now.Day(), st.Hour, 0, 0, 0, time.UTC)
	if now.Before(due) {
		due = due.AddDate(0, 0, -1)
	}
	if last := s.backupState(ctx); last != nil && last.Automatic && !last.LastRun.Before(due) {
		return // ya se hizo (bien o mal) el de esta vuelta
	}
	if _, err := s.RunBackup(ctx, nil, ""); err != nil && s.Log != nil {
		s.Log.Error("respaldo automático", "err", err)
	}
}

// RestoreBackup reemplaza la base por la del respaldo (administradores). Solo si es de
// este servidor (mismas claves); si no, hay que usar el comando del servidor, que
// también deja los secretos. Después hay que reiniciar el servidor (lo hace quien llama).
func (s *Service) RestoreBackup(ctx context.Context, op *store.Operator, data []byte, password, ip string) error {
	files, created, err := backup.Decrypt(data, password)
	if err != nil {
		return err
	}
	m, sec, err := backup.Read(files)
	if err != nil {
		return err
	}
	if !bytes.Equal(sec.Pepper, s.Cfg.Pepper) || !bytes.Equal(sec.TOTPEncKey, s.Cfg.TOTPEncKey) {
		return ErrBackupOtherServer
	}
	rt := &s.backups
	rt.mu.Lock()
	if rt.running {
		rt.mu.Unlock()
		return ErrBackupRunning
	}
	rt.running = true
	rt.mu.Unlock()
	defer func() {
		rt.mu.Lock()
		rt.running = false
		rt.mu.Unlock()
	}()
	// Nadie más usando la base: se cortan presencias, sesiones y terminales.
	if s.Presence != nil {
		s.Presence.Shutdown()
	}
	if s.Relay != nil {
		s.Relay.Shutdown()
	}
	if s.Terminals != nil {
		s.Terminals.Shutdown()
	}
	if err := backup.Restore(ctx, s.Store.Pool(), files); err != nil {
		return fmt.Errorf("restaurar: %w", err)
	}
	// La auditoría queda en la base restaurada.
	s.audit(ctx, store.AuditEvent{Type: "backup_restored", Actor: "operator:" + op.Username, OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"created": created, "schema_version": m.SchemaVersion, "app_version": m.AppVersion}})
	return nil
}
