package app

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"time"

	"soporte/server/internal/auth"
	"soporte/server/internal/store"
	"soporte/server/internal/tokens"
)

// Instaladores reutilizables por empresa: el mismo programa sirve para muchas PCs y
// cada una queda en esa empresa. Los crea y los anula cualquier técnico (como los
// códigos). Tener el archivo o el enlace solo permite agregar una PC: no da acceso a
// ninguna, y cada alta queda en la auditoría y sale en los avisos.

var (
	ErrInstallerNotFound = errors.New("el instalador no existe o se anuló")
	ErrInstallerClosed   = errors.New("el instalador venció o llegó a su límite de PCs")
)

const (
	MaxInstallerDays = 3650
	MaxInstallerUses = 10000
)

var installerAAD = []byte("company-installer-token")

// InstallerView es un instalador como lo ve la consola, con su enlace y su comando.
type InstallerView struct {
	*store.Installer
	Open    bool   `json:"open"`
	Link    string `json:"link"`
	Command string `json:"command"`
}

func (s *Service) installerToken(i *store.Installer) (string, error) {
	b, err := auth.Open(s.Cfg.TOTPEncKey, i.TokenSealed, installerAAD)
	if err != nil {
		return "", errors.New("no se pudo descifrar el instalador (¿cambió TOTP_ENC_KEY?)")
	}
	return string(b), nil
}

func (s *Service) installerView(i *store.Installer) (*InstallerView, error) {
	tok, err := s.installerToken(i)
	if err != nil {
		return nil, err
	}
	origin := s.Cfg.PublicOrigin()
	return &InstallerView{Installer: i, Open: i.Open(s.now()),
		// En el fragmento (#) el token no llega a los registros de ningún servidor.
		Link: origin + "/instalar#" + tok, Command: installCommand(origin, tok)}, nil
}

// installCommand instala sin cuadros desde un PowerShell de administrador (o como SYSTEM:
// política de grupo, RMM). El archivo lleva un nombre al azar para que nadie pueda
// dejar otro en su lugar en una carpeta temporal compartida.
func installCommand(origin, tok string) string {
	return `$ErrorActionPreference='Stop'; [Net.ServicePointManager]::SecurityProtocol='Tls12'; ` +
		`$f=Join-Path $env:TEMP ([guid]::NewGuid().ToString()+'.exe'); ` +
		`Invoke-WebRequest -UseBasicParsing -Method Post -Uri '` + origin + `/api/public/installer' -Body @{token='` + tok + `'} -OutFile $f; ` +
		`$p=Start-Process $f -ArgumentList '--install' -Wait -PassThru; Remove-Item $f; ` +
		`if ($p.ExitCode -eq 0) {'OK'} else {throw "error $($p.ExitCode)"}`
}

// CreateInstallerFor crea un instalador reutilizable. days 0: no vence; maxUses 0: sin límite.
func (s *Service) CreateInstallerFor(ctx context.Context, op *store.Operator, companyID int64, days, maxUses int, ip string) (*InstallerView, error) {
	if days < 0 || days > MaxInstallerDays {
		return nil, Invalid("la validez va de 1 a 3650 días (0 = sin vencimiento)")
	}
	if maxUses < 0 || maxUses > MaxInstallerUses {
		return nil, Invalid("el límite va de 1 a 10000 PCs (0 = sin límite)")
	}
	tok, err := tokens.New()
	if err != nil {
		return nil, err
	}
	h, _ := tokens.Hash(tok)
	sealed, err := auth.Seal(s.Cfg.TOTPEncKey, []byte(tok), installerAAD)
	if err != nil {
		return nil, err
	}
	now := s.now()
	var exp *time.Time
	if days > 0 {
		exp = ptr(now.Add(time.Duration(days) * 24 * time.Hour))
	}
	var limit *int
	if maxUses > 0 {
		limit = &maxUses
	}
	i, err := s.Store.CreateInstaller(ctx, companyID, h, sealed, op.ID, now, exp, limit)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrUnknownCompany
	}
	if err != nil {
		return nil, err
	}
	s.audit(ctx, store.AuditEvent{Type: "company_installer_created", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"installer_id": i.ID, "company": i.Company, "days": days, "max_uses": maxUses}})
	return s.installerView(i)
}

// ListInstallers devuelve los instaladores de una empresa.
func (s *Service) ListInstallers(ctx context.Context, companyID int64) ([]*InstallerView, error) {
	list, err := s.Store.ListInstallers(ctx, companyID)
	if err != nil {
		return nil, err
	}
	out := make([]*InstallerView, 0, len(list))
	for _, i := range list {
		v, err := s.installerView(i)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// DeleteInstaller anula un instalador.
func (s *Service) DeleteInstaller(ctx context.Context, op *store.Operator, id int64, ip string) error {
	i, err := s.Store.Installer(ctx, id)
	if err == nil {
		err = s.Store.DeleteInstaller(ctx, id)
	}
	if errors.Is(err, store.ErrNotFound) {
		return ErrInstallerNotFound
	}
	if err != nil {
		return err
	}
	s.audit(ctx, store.AuditEvent{Type: "company_installer_deleted", Actor: actorOf(op), OperatorID: &op.ID, IP: optIP(ip),
		Meta: map[string]any{"installer_id": id, "company": i.Company, "uses": i.Uses}})
	return nil
}

// InstallerTokenByID devuelve el token para bajar el instalador desde la consola.
func (s *Service) InstallerTokenByID(ctx context.Context, id int64) (string, error) {
	i, err := s.Store.Installer(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return "", ErrInstallerNotFound
	}
	if err != nil {
		return "", err
	}
	if !i.Open(s.now()) {
		return "", ErrInstallerClosed
	}
	return s.installerToken(i)
}

// CheckInstaller comprueba el token de un enlace antes de entregar el programa.
func (s *Service) CheckInstaller(ctx context.Context, tok, ip string) error {
	if !s.publicAllowed(ip) {
		return ErrRateLimited
	}
	h, err := tokens.Hash(tok)
	if err != nil {
		s.publicFail(ip)
		return ErrInstallerNotFound
	}
	i, err := s.Store.InstallerByToken(ctx, h)
	if errors.Is(err, store.ErrNotFound) {
		s.publicFail(ip)
		return ErrInstallerNotFound
	}
	if err != nil {
		return err
	}
	if !i.Open(s.now()) {
		return ErrInstallerClosed
	}
	return nil
}

// ReinstallMessage es lo que firma un equipo con su clave anterior para demostrar que
// es el mismo al reinstalar (igual que device::reinstall_message en el agente). Lleva
// el token y la clave nueva: la firma no sirve para otra inscripción.
func ReinstallMessage(token, newPublicKey string) []byte {
	return []byte("OpenConnect-device-reinstall-v1\n" + token + "\n" + newPublicKey)
}

// provenDevice devuelve el id del equipo anterior si la firma lo demuestra; si no, "".
func (s *Service) provenDevice(ctx context.Context, req EnrollRequest) string {
	if req.PrevDevice == "" || req.PrevSig == "" {
		return ""
	}
	sig, err := base64.RawURLEncoding.DecodeString(req.PrevSig)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return ""
	}
	d, err := s.Store.Device(ctx, req.PrevDevice)
	if err != nil || !ed25519.Verify(ed25519.PublicKey(d.PublicKey), ReinstallMessage(req.Token, req.PublicKey), sig) {
		return ""
	}
	return d.ID
}
