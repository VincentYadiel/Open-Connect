package backup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/cloudsoda/go-smb2"
	"github.com/jlaffaye/ftp"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Destinos de los respaldos.
const (
	KindLocal = "local" // carpeta del servidor (BACKUP_DIR)
	KindSMB   = "smb"   // carpeta compartida de Windows o Samba
	KindFTP   = "ftp"   // FTP o FTPS (TLS explícito)
	KindSFTP  = "sftp"
	KindS3    = "s3" // Amazon S3 o compatible (Backblaze B2, Wasabi, MinIO…)
)

const dialTimeout = 20 * time.Second

// Config es dónde se guardan los respaldos. Password y SecretKey son secretos: se
// guardan cifrados y no vuelven a la consola.
type Config struct {
	Kind string `json:"kind"`
	// SMB, FTP, SFTP
	Host     string `json:"host,omitempty"`
	Port     int    `json:"port,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
	Dir      string `json:"dir,omitempty"`    // carpeta en el servidor remoto
	Share    string `json:"share,omitempty"`  // SMB: nombre del recurso compartido
	Domain   string `json:"domain,omitempty"` // SMB
	TLS      bool   `json:"tls,omitempty"`    // FTP: TLS explícito (FTPS)
	HostKey  string `json:"host_key,omitempty"`
	// S3
	Endpoint  string `json:"endpoint,omitempty"` // https://s3.us-east-1.amazonaws.com
	Region    string `json:"region,omitempty"`
	Bucket    string `json:"bucket,omitempty"`
	Prefix    string `json:"prefix,omitempty"`
	AccessKey string `json:"access_key,omitempty"`
	SecretKey string `json:"secret_key,omitempty"`
	PathStyle bool   `json:"path_style,omitempty"`
}

// Entry es un respaldo guardado en el destino.
type Entry struct {
	Name string    `json:"name"`
	Size int64     `json:"size"`
	Time time.Time `json:"time"`
}

// Dest guarda, lista, lee y borra respaldos.
type Dest interface {
	Put(ctx context.Context, name string, data []byte) error
	List(ctx context.Context) ([]Entry, error)
	Get(ctx context.Context, name string) ([]byte, error)
	Delete(ctx context.Context, name string) error
	Close() error
}

// ErrHostKey: el servidor SFTP presentó una clave que no es la confirmada (o no hay
// ninguna confirmada). Fingerprint es la que presentó, para que el administrador la
// compare y la confirme.
type ErrHostKey struct{ Fingerprint string }

func (e *ErrHostKey) Error() string {
	return "clave del servidor SFTP sin confirmar: " + e.Fingerprint
}

var nameRe = regexp.MustCompile(`^openconnect-[0-9]{8}-[0-9]{6}(-[a-z0-9]{1,8})?\.ocbak$`)

// FileName es el nombre de un respaldo hecho en t.
func FileName(t time.Time) string {
	return "openconnect-" + t.UTC().Format("20060102-150405") + ".ocbak"
}

// ValidName dice si name es un nombre de respaldo (los únicos que se listan, leen o borran).
func ValidName(name string) bool { return nameRe.MatchString(name) }

func sortEntries(list []Entry) []Entry {
	sort.Slice(list, func(i, j int) bool { return list[i].Name > list[j].Name }) // nuevos primero
	if list == nil {
		list = []Entry{}
	}
	return list
}

// Validate revisa la configuración (sin conectarse).
func (c *Config) Validate() error {
	host := func() error {
		if c.Host == "" || len(c.Host) > 253 || strings.ContainsAny(c.Host, "/\\ @") {
			return errors.New("falta el servidor (nombre o IP)")
		}
		if c.Port < 0 || c.Port > 65535 {
			return errors.New("puerto inválido")
		}
		return nil
	}
	if len(c.Dir) > 512 || strings.Contains(c.Dir, "..") {
		return errors.New("carpeta inválida")
	}
	switch c.Kind {
	case KindLocal:
		return nil
	case KindSMB:
		if err := host(); err != nil {
			return err
		}
		if c.Share == "" || strings.ContainsAny(c.Share, "/\\") {
			return errors.New("falta el recurso compartido")
		}
	case KindFTP, KindSFTP:
		if err := host(); err != nil {
			return err
		}
		if c.User == "" {
			return errors.New("falta el usuario")
		}
	case KindS3:
		if !strings.HasPrefix(c.Endpoint, "https://") && !strings.HasPrefix(c.Endpoint, "http://") {
			return errors.New("el endpoint de S3 tiene que empezar con https://")
		}
		if c.Bucket == "" || c.AccessKey == "" || c.Region == "" {
			return errors.New("faltan el bucket, la región o la clave de acceso")
		}
		if len(c.Prefix) > 256 || strings.Contains(c.Prefix, "..") {
			return errors.New("prefijo inválido")
		}
	default:
		return errors.New("destino desconocido")
	}
	return nil
}

// Open se conecta al destino. localDir es la carpeta del servidor para KindLocal.
func Open(ctx context.Context, c Config, localDir string) (Dest, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	switch c.Kind {
	case KindLocal:
		if localDir == "" {
			return nil, errors.New("este servidor no tiene carpeta de respaldos (BACKUP_DIR)")
		}
		if err := os.MkdirAll(localDir, 0o700); err != nil {
			return nil, err
		}
		return localDest{dir: localDir}, nil
	case KindSFTP:
		return openSFTP(ctx, c)
	case KindFTP:
		return openFTP(ctx, c)
	case KindSMB:
		return openSMB(ctx, c)
	case KindS3:
		return newS3(c), nil
	}
	return nil, errors.New("destino desconocido")
}

// ---------- Carpeta del servidor ----------

type localDest struct{ dir string }

func (d localDest) Put(_ context.Context, name string, data []byte) error {
	tmp := filepath.Join(d.dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(d.dir, name))
}

func (d localDest) List(context.Context) ([]Entry, error) {
	des, err := os.ReadDir(d.dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range des {
		if !ValidName(e.Name()) {
			continue
		}
		if fi, err := e.Info(); err == nil {
			out = append(out, Entry{Name: e.Name(), Size: fi.Size(), Time: fi.ModTime()})
		}
	}
	return sortEntries(out), nil
}

func (d localDest) Get(_ context.Context, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	return os.ReadFile(filepath.Join(d.dir, name))
}

func (d localDest) Delete(_ context.Context, name string) error {
	if !ValidName(name) {
		return os.ErrNotExist
	}
	return os.Remove(filepath.Join(d.dir, name))
}

func (localDest) Close() error { return nil }

// ---------- SFTP ----------

// Fingerprint es la huella SHA256 de una clave SSH, como la muestra ssh-keygen.
func Fingerprint(k ssh.PublicKey) string {
	h := sha256.Sum256(k.Marshal())
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(h[:])
}

type sftpDest struct {
	conn *ssh.Client
	cl   *sftp.Client
	dir  string
}

func addr(host string, port, def int) string {
	if port == 0 {
		port = def
	}
	return net.JoinHostPort(host, strconv.Itoa(port))
}

func openSFTP(ctx context.Context, c Config) (Dest, error) {
	cfg := &ssh.ClientConfig{
		User: c.User,
		Auth: []ssh.AuthMethod{ssh.Password(c.Password)},
		// La clave del servidor se confirma una vez (la muestra «Probar») y queda fija.
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			if fp := Fingerprint(key); fp != c.HostKey {
				return &ErrHostKey{Fingerprint: fp}
			}
			return nil
		},
		Timeout: dialTimeout,
	}
	var d net.Dialer
	raw, err := d.DialContext(ctx, "tcp", addr(c.Host, c.Port, 22))
	if err != nil {
		return nil, err
	}
	sc, chans, reqs, err := ssh.NewClientConn(raw, addr(c.Host, c.Port, 22), cfg)
	if err != nil {
		raw.Close()
		var hk *ErrHostKey
		if errors.As(err, &hk) {
			return nil, hk
		}
		return nil, err
	}
	conn := ssh.NewClient(sc, chans, reqs)
	cl, err := sftp.NewClient(conn)
	if err != nil {
		conn.Close()
		return nil, err
	}
	dir := c.Dir
	if dir == "" {
		dir = "."
	}
	if err := cl.MkdirAll(dir); err != nil {
		cl.Close()
		conn.Close()
		return nil, fmt.Errorf("carpeta %s: %w", dir, err)
	}
	return &sftpDest{conn: conn, cl: cl, dir: dir}, nil
}

func (d *sftpDest) Put(_ context.Context, name string, data []byte) error {
	tmp := path.Join(d.dir, "."+name+".tmp")
	f, err := d.cl.Create(tmp)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = d.cl.Remove(path.Join(d.dir, name))
	return d.cl.Rename(tmp, path.Join(d.dir, name))
}

func (d *sftpDest) List(context.Context) ([]Entry, error) {
	fis, err := d.cl.ReadDir(d.dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, fi := range fis {
		if ValidName(fi.Name()) {
			out = append(out, Entry{Name: fi.Name(), Size: fi.Size(), Time: fi.ModTime()})
		}
	}
	return sortEntries(out), nil
}

func (d *sftpDest) Get(_ context.Context, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	f, err := d.cl.Open(path.Join(d.dir, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxFile))
}

func (d *sftpDest) Delete(_ context.Context, name string) error {
	if !ValidName(name) {
		return os.ErrNotExist
	}
	return d.cl.Remove(path.Join(d.dir, name))
}

func (d *sftpDest) Close() error {
	d.cl.Close()
	return d.conn.Close()
}

// ---------- FTP / FTPS ----------

type ftpDest struct {
	c   *ftp.ServerConn
	dir string
}

func openFTP(ctx context.Context, c Config) (Dest, error) {
	opts := []ftp.DialOption{ftp.DialWithTimeout(dialTimeout), ftp.DialWithContext(ctx)}
	if c.TLS {
		opts = append(opts, ftp.DialWithExplicitTLS(&tls.Config{ServerName: c.Host, MinVersion: tls.VersionTLS12}))
	}
	conn, err := ftp.Dial(addr(c.Host, c.Port, 21), opts...)
	if err != nil {
		return nil, err
	}
	if err := conn.Login(c.User, c.Password); err != nil {
		conn.Quit()
		return nil, fmt.Errorf("usuario o contraseña: %w", err)
	}
	dir := strings.TrimSuffix(c.Dir, "/")
	if dir != "" {
		// Crear la carpeta si no existe, de a un nivel (los errores de «ya existe» se ignoran).
		cur := ""
		if strings.HasPrefix(dir, "/") {
			cur = "/"
		}
		for _, p := range strings.Split(strings.Trim(dir, "/"), "/") {
			if cur == "" || cur == "/" {
				cur += p
			} else {
				cur += "/" + p
			}
			_ = conn.MakeDir(cur)
		}
		if err := conn.ChangeDir(dir); err != nil {
			conn.Quit()
			return nil, fmt.Errorf("carpeta %s: %w", dir, err)
		}
	}
	return &ftpDest{c: conn, dir: dir}, nil
}

func (d *ftpDest) Put(_ context.Context, name string, data []byte) error {
	tmp := "." + name + ".tmp"
	if err := d.c.Stor(tmp, bytes.NewReader(data)); err != nil {
		return err
	}
	_ = d.c.Delete(name)
	return d.c.Rename(tmp, name)
}

func (d *ftpDest) List(context.Context) ([]Entry, error) {
	list, err := d.c.List("")
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, e := range list {
		if e.Type == ftp.EntryTypeFile && ValidName(e.Name) {
			out = append(out, Entry{Name: e.Name, Size: int64(e.Size), Time: e.Time})
		}
	}
	return sortEntries(out), nil
}

func (d *ftpDest) Get(_ context.Context, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	r, err := d.c.Retr(name)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	return io.ReadAll(io.LimitReader(r, maxFile))
}

func (d *ftpDest) Delete(_ context.Context, name string) error {
	if !ValidName(name) {
		return os.ErrNotExist
	}
	return d.c.Delete(name)
}

func (d *ftpDest) Close() error { return d.c.Quit() }

// ---------- SMB (carpeta de red) ----------

type smbDest struct {
	conn  net.Conn
	sess  *smb2.Session
	share *smb2.Share
	dir   string
}

func openSMB(ctx context.Context, c Config) (Dest, error) {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", addr(c.Host, c.Port, 445))
	if err != nil {
		return nil, err
	}
	dialer := &smb2.Dialer{Initiator: &smb2.NTLMInitiator{User: c.User, Password: c.Password, Domain: c.Domain}}
	sess, err := dialer.DialConn(ctx, conn, addr(c.Host, c.Port, 445))
	if err != nil {
		conn.Close()
		return nil, fmt.Errorf("usuario o contraseña: %w", err)
	}
	share, err := sess.Mount(`\\` + c.Host + `\` + c.Share)
	if err != nil {
		_ = sess.Logoff()
		conn.Close()
		return nil, fmt.Errorf("recurso compartido %s: %w", c.Share, err)
	}
	dir := strings.Trim(strings.ReplaceAll(c.Dir, "/", `\`), `\`)
	if dir != "" {
		if err := share.MkdirAll(dir, 0o700); err != nil {
			share.Umount()
			_ = sess.Logoff()
			conn.Close()
			return nil, fmt.Errorf("carpeta %s: %w", dir, err)
		}
	}
	return &smbDest{conn: conn, sess: sess, share: share, dir: dir}, nil
}

func (d *smbDest) p(name string) string {
	if d.dir == "" {
		return name
	}
	return d.dir + `\` + name
}

func (d *smbDest) Put(_ context.Context, name string, data []byte) error {
	tmp := d.p("." + name + ".tmp")
	if err := d.share.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	_ = d.share.Remove(d.p(name))
	return d.share.Rename(tmp, d.p(name))
}

func (d *smbDest) List(context.Context) ([]Entry, error) {
	dir := d.dir
	if dir == "" {
		dir = "."
	}
	fis, err := d.share.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, fi := range fis {
		if !fi.IsDir() && ValidName(fi.Name()) {
			out = append(out, Entry{Name: fi.Name(), Size: fi.Size(), Time: fi.ModTime()})
		}
	}
	return sortEntries(out), nil
}

func (d *smbDest) Get(_ context.Context, name string) ([]byte, error) {
	if !ValidName(name) {
		return nil, os.ErrNotExist
	}
	f, err := d.share.Open(d.p(name))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxFile))
}

func (d *smbDest) Delete(_ context.Context, name string) error {
	if !ValidName(name) {
		return os.ErrNotExist
	}
	return d.share.Remove(d.p(name))
}

func (d *smbDest) Close() error {
	_ = d.share.Umount()
	_ = d.sess.Logoff()
	return d.conn.Close()
}
