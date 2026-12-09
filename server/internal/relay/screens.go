package relay

import "errors"

// Varias pantallas (decisión del usuario, 2026-11-29): el agente manda la lista de
// pantallas y cuál está mostrando (-1 = todas juntas); la consola elige con
// select_screen. Empieza en la principal.
const (
	MaxScreens    = 16
	maxScreenSide = 16384
	maxScreenPos  = 1 << 20
)

type ScreenInfo struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Width   int  `json:"width"`
	Height  int  `json:"height"`
	Primary bool `json:"primary"`
}

// ScreensMsg (agente → consola): {"type":"screens","screens":[…],"selected":0}.
type ScreensMsg struct {
	Type     string       `json:"type"`
	Screens  []ScreenInfo `json:"screens"`
	Selected *int         `json:"selected"`
}

// SelectScreenMsg (consola → agente): {"type":"select_screen","index":1} (-1 = todas).
type SelectScreenMsg struct {
	Type  string `json:"type"`
	Index *int   `json:"index"`
}

func decodeScreens(data []byte) (ScreensMsg, error) {
	var m ScreensMsg
	if err := strictUnmarshal(data, &m); err != nil {
		return m, err
	}
	if m.Type != "screens" || len(m.Screens) == 0 || len(m.Screens) > MaxScreens || m.Selected == nil ||
		*m.Selected < -1 || *m.Selected >= len(m.Screens) {
		return m, errors.New("lista de pantallas inválida")
	}
	primaries := 0
	for _, s := range m.Screens {
		if s.Width <= 0 || s.Height <= 0 || s.Width > maxScreenSide || s.Height > maxScreenSide ||
			s.X < -maxScreenPos || s.X > maxScreenPos || s.Y < -maxScreenPos || s.Y > maxScreenPos {
			return m, errors.New("pantalla inválida")
		}
		if s.Primary {
			primaries++
		}
	}
	if primaries > 1 {
		return m, errors.New("más de una pantalla principal")
	}
	return m, nil
}

func decodeSelectScreen(data []byte) (SelectScreenMsg, error) {
	var m SelectScreenMsg
	if err := strictUnmarshal(data, &m); err != nil {
		return m, err
	}
	if m.Type != "select_screen" || m.Index == nil || *m.Index < -1 || *m.Index >= MaxScreens {
		return m, errors.New("select_screen inválido")
	}
	return m, nil
}
