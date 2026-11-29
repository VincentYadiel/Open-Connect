// Comando fakeagent: agente de prueba en Go para probar el flujo completo sin Windows.
//
// Lee el ticket del overlay de un .exe descargado (o de -ticket/-server), hace el
// handshake, abre el WebSocket con el token en Authorization, da (o niega) el
// consentimiento y envía una imagen JPEG de prueba que se mueve. Imprime las
// entradas de mouse y teclado que recibe.
//
//	fakeagent -file OpenConnect.exe
//	fakeagent -server https://ayuda.example -ticket XXXX -deny
//	fakeagent -file agente.exe -resolve 127.0.0.1:443 -insecure   # directo a Caddy en el LXC
package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"soporte/server/internal/overlay"
)

func main() {
	file := flag.String("file", "", ".exe descargado con el overlay del ticket")
	server := flag.String("server", "", "URL del servidor (si no se usa -file)")
	ticket := flag.String("ticket", "", "ticket del agente (si no se usa -file)")
	hostname := flag.String("hostname", "FAKE-PC", "hostname a informar")
	user := flag.String("user", "prueba", "usuario de Windows a informar")
	deny := flag.Bool("deny", false, "negar el consentimiento")
	fps := flag.Int("fps", 5, "cuadros por segundo")
	width := flag.Int("width", 1280, "ancho de la imagen")
	height := flag.Int("height", 720, "alto de la imagen")
	insecure := flag.Bool("insecure", false, "no verificar el certificado TLS (solo laboratorio)")
	resolve := flag.String("resolve", "", "conectarse a esta IP:puerto en vez de resolver el host (como curl --resolve)")
	flag.Parse()

	if *file != "" {
		b, err := os.ReadFile(*file)
		if err != nil {
			log.Fatal(err)
		}
		p, err := overlay.Parse(b)
		if err != nil {
			log.Fatal(err)
		}
		*server, *ticket = p.Server, p.Ticket
	}
	if *server == "" || *ticket == "" {
		log.Fatal("hace falta -file o -server y -ticket")
	}

	client := httpClient(*insecure, *resolve)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	hs, err := handshake(ctx, client, *server, *ticket, *hostname, *user)
	if err != nil {
		log.Fatal("handshake: ", err)
	}
	log.Printf("handshake OK: sesión %s", hs.SessionID)

	conn, _, err := websocket.Dial(ctx, hs.WSURL, &websocket.DialOptions{
		HTTPClient: client,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + hs.WSToken}},
	})
	if err != nil {
		log.Fatal("websocket: ", err)
	}
	defer conn.CloseNow()
	log.Print("conectado; esperando mensajes")

	var capturing atomic.Bool
	go func() {
		<-ctx.Done()
		// Ctrl+C: el "usuario" corta la sesión.
		wctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = conn.Write(wctx, websocket.MessageText, []byte(`{"type":"end","reason":"user"}`))
		_ = conn.Close(websocket.StatusNormalClosure, "")
	}()

	for {
		typ, data, err := conn.Read(context.Background())
		if err != nil {
			log.Printf("conexión cerrada: %v", err)
			return
		}
		if typ != websocket.MessageText {
			continue
		}
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		switch m["type"] {
		case "state":
			log.Printf("estado: %v (consola: %v)", m["state"], m["console"])
			if m["state"] == "agent_connected" && !capturing.Load() {
				granted := !*deny
				log.Printf("consentimiento: %v", granted)
				msg, _ := json.Marshal(map[string]any{"type": "consent", "granted": granted})
				_ = conn.Write(ctx, websocket.MessageText, msg)
				if granted {
					capturing.Store(true)
					scr, _ := json.Marshal(map[string]any{"type": "screen", "width": *width, "height": *height})
					_ = conn.Write(ctx, websocket.MessageText, scr)
					go stream(ctx, conn, *fps, *width, *height)
				}
			}
		case "input":
			log.Printf("entrada: %s", data)
		case "ended":
			log.Printf("sesión terminada: %v", m["reason"])
			return
		default:
			log.Printf("mensaje: %s", data)
		}
	}
}

type handshakeResp struct {
	SessionID string `json:"session_id"`
	WSURL     string `json:"ws_url"`
	WSToken   string `json:"ws_token"`
}

func handshake(ctx context.Context, c *http.Client, server, ticket, hostname, user string) (*handshakeResp, error) {
	body, _ := json.Marshal(map[string]string{"ticket": ticket, "hostname": hostname, "username": user})
	req, err := http.NewRequestWithContext(ctx, "POST", strings.TrimRight(server, "/")+"/api/agent/handshake", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var e struct{ Error string }
		_ = json.NewDecoder(resp.Body).Decode(&e)
		return nil, fmt.Errorf("estado %d: %s", resp.StatusCode, e.Error)
	}
	var hs handshakeResp
	if err := json.NewDecoder(resp.Body).Decode(&hs); err != nil {
		return nil, err
	}
	if _, err := url.Parse(hs.WSURL); err != nil || hs.WSToken == "" {
		return nil, errors.New("respuesta de handshake inválida")
	}
	return &hs, nil
}

func httpClient(insecure bool, resolve string) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if insecure {
		tr.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // solo laboratorio, con -insecure explícito
	}
	if resolve != "" {
		d := &net.Dialer{Timeout: 10 * time.Second}
		tr.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return d.DialContext(ctx, network, resolve)
		}
	}
	return &http.Client{Transport: tr, Timeout: 0}
}

// stream envía una imagen de prueba: degradado con una barra que se mueve.
func stream(ctx context.Context, conn *websocket.Conn, fps, w, h int) {
	if fps < 1 {
		fps = 1
	}
	t := time.NewTicker(time.Second / time.Duration(fps))
	defer t.Stop()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	var buf bytes.Buffer
	for n := 0; ; n++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		bar := (n * 16) % w
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				c := color.RGBA{uint8(x * 255 / w), uint8(y * 255 / h), 120, 255}
				if x >= bar && x < bar+40 {
					c = color.RGBA{255, 255, 255, 255}
				}
				img.SetRGBA(x, y, c)
			}
		}
		buf.Reset()
		buf.WriteByte(0x01) // canal de video (ver docs/protocolo.md)
		if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
			log.Print(err)
			return
		}
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		err := conn.Write(wctx, websocket.MessageBinary, buf.Bytes())
		cancel()
		if err != nil {
			return
		}
	}
}
