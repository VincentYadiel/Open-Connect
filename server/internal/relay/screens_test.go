package relay

import (
	"context"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestScreensListAndSelect(t *testing.T) {
	e := newEnv(t, testConfig())
	agent, console := e.connectAndConsent("s")
	two := []map[string]any{
		{"x": 0, "y": 0, "width": 1920, "height": 1080, "primary": true},
		{"x": 1920, "y": -200, "width": 1280, "height": 1024, "primary": false},
	}
	send(t, agent, map[string]any{"type": "screens", "screens": two, "selected": 0})
	got := readUntil(t, console, "screens", "")
	if len(got["screens"].([]any)) != 2 || got["selected"] != float64(0) {
		t.Fatal(got)
	}
	send(t, console, map[string]any{"type": "select_screen", "index": -1})
	if v := readUntil(t, agent, "select_screen", ""); v["index"] != float64(-1) {
		t.Fatal(v)
	}
}

func TestScreensBeforeConsentEndsSession(t *testing.T) {
	e := newEnv(t, testConfig())
	console := e.dial("/console", "s")
	readUntil(t, console, "state", StateWaiting)
	agent := e.dial("/agent", "s")
	readUntil(t, agent, "state", StateAgentConnected)
	send(t, agent, map[string]any{"type": "screens", "selected": 0,
		"screens": []map[string]any{{"x": 0, "y": 0, "width": 800, "height": 600, "primary": true}}})
	if r := e.ev.waitEnded(t); r != ReasonProtocol {
		t.Fatalf("razón %q", r)
	}
}

func TestBadScreensFromAgent(t *testing.T) {
	ok := map[string]any{"x": 0, "y": 0, "width": 800, "height": 600, "primary": true}
	many := make([]map[string]any, MaxScreens+1)
	for i := range many {
		many[i] = map[string]any{"x": i * 800, "y": 0, "width": 800, "height": 600, "primary": false}
	}
	for name, m := range map[string]map[string]any{
		"vacía":                {"type": "screens", "screens": []any{}, "selected": 0},
		"demasiadas":           {"type": "screens", "screens": many, "selected": 0},
		"elegida fuera":        {"type": "screens", "screens": []any{ok}, "selected": 1},
		"sin elegida":          {"type": "screens", "screens": []any{ok}},
		"tamaño cero":          {"type": "screens", "screens": []any{map[string]any{"x": 0, "y": 0, "width": 0, "height": 600, "primary": true}}, "selected": 0},
		"dos principales":      {"type": "screens", "screens": []any{ok, ok}, "selected": 0},
		"campo extra":          {"type": "screens", "screens": []any{ok}, "selected": 0, "name": "x"},
		"posición disparatada": {"type": "screens", "screens": []any{map[string]any{"x": 1 << 30, "y": 0, "width": 800, "height": 600, "primary": true}}, "selected": 0},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testConfig())
			agent, _ := e.connectAndConsent("s")
			send(t, agent, m)
			if r := e.ev.waitEnded(t); r != ReasonProtocol {
				t.Fatalf("razón %q", r)
			}
		})
	}
}

func TestBadSelectScreenClosesConsole(t *testing.T) {
	for name, m := range map[string]map[string]any{
		"fuera de rango": {"type": "select_screen", "index": MaxScreens},
		"menor que -1":   {"type": "select_screen", "index": -2},
		"sin índice":     {"type": "select_screen"},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, testConfig())
			agent, console := e.connectAndConsent("s")
			send(t, console, m)
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			for {
				if _, _, err := console.Read(ctx); err != nil {
					if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
						t.Fatalf("se esperaba rechazo: %v", err)
					}
					break
				}
			}
			if v := readUntil(t, agent, "state", ""); v["console"] != false {
				t.Fatal(v)
			}
		})
	}
}
