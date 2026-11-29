package overlay

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	exe := append([]byte("MZ"), bytes.Repeat([]byte{0x90}, 1000)...)
	ov, err := Build(Payload{Server: "https://ayuda.test", Ticket: "abc"})
	if err != nil {
		t.Fatal(err)
	}
	file := append(append([]byte{}, exe...), ov...)
	p, err := Parse(file)
	if err != nil {
		t.Fatal(err)
	}
	if p.V != 1 || p.Server != "https://ayuda.test" || p.Ticket != "abc" {
		t.Fatalf("%+v", p)
	}
	if !bytes.HasPrefix(file, exe) {
		t.Fatal("el .exe original cambió")
	}
}

func TestParseErrors(t *testing.T) {
	if _, err := Parse([]byte("MZ sin overlay")); err != ErrNotFound {
		t.Fatal(err)
	}
	bad := append([]byte("xx"), 0xff, 0xff, 0xff, 0x7f)
	bad = append(bad, Magic...)
	if _, err := Parse(bad); err == nil {
		t.Fatal("largo inválido aceptado")
	}
	ov, _ := Build(Payload{Server: "s", Ticket: "t"})
	ov[0] = '['
	if _, err := Parse(ov); err == nil {
		t.Fatal("JSON inválido aceptado")
	}
}

func TestEnrollPayload(t *testing.T) {
	ov, err := Build(Payload{Server: "https://ayuda.test", Enroll: "tok"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := Parse(ov)
	if err != nil || p.Enroll != "tok" || p.Ticket != "" {
		t.Fatalf("%+v %v", p, err)
	}
	// Exactamente uno de los dos: ticket o inscripción.
	for _, bad := range []Payload{{Server: "s"}, {Ticket: "t", Enroll: "e"}} {
		ov, _ := Build(bad)
		if _, err := Parse(ov); err == nil {
			t.Fatalf("aceptado: %+v", bad)
		}
	}
}
