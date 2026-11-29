package overlay

import (
	"bytes"
	"testing"
)

// FuzzParse: el overlay viene al final de un .exe que puede haber tocado cualquiera.
// Parse nunca debe entrar en pánico, y lo que acepta vuelve a armarse igual.
func FuzzParse(f *testing.F) {
	good, _ := Build(Payload{Server: "https://ayuda.test", Ticket: "t", UpdateKey: "ab", Brand: "Acme"})
	f.Add(append([]byte("MZ"), good...))
	f.Add([]byte(Magic))
	f.Add([]byte{0xff, 0xff, 0xff, 0x7f, 'S', 'O', 'P', 'T', 'K', 'T', '0', '1'})
	f.Fuzz(func(t *testing.T, data []byte) {
		p, err := Parse(data)
		if err != nil {
			return
		}
		again, err := Build(p)
		if err != nil {
			t.Fatalf("aceptó algo que no puede volver a armar: %v", err)
		}
		q, err := Parse(again)
		if err != nil || q != p {
			t.Fatalf("ida y vuelta: %+v %+v %v", p, q, err)
		}
		if !bytes.HasSuffix(data, []byte(Magic)) {
			t.Fatal("aceptó un archivo sin la marca")
		}
	})
}
