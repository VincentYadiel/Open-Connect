package i18n

import "testing"

func TestMessage(t *testing.T) {
	for in, want := range map[string]string{
		"el equipo no está en línea":                                                    "the computer is not online",
		"conectar con el destino: usuario o contraseña: STATUS_LOGON_FAILURE":           "connecting to the destination: user or password: STATUS_LOGON_FAILURE",
		"la lista no incluye tu red actual (10.0.0.1): te dejaría afuera de la consola": "the list doesn't include your current network (10.0.0.1): it would lock you out of the console",
		"algo que no está": "algo que no está",
	} {
		if got := Message(EN, in); got != want {
			t.Errorf("%q: %q", in, got)
		}
		if got := Message(ES, in); got != in {
			t.Errorf("es: %q", got)
		}
	}
	if T(EN, "Guardar") != "Save" || T(ES, "Guardar") != "Guardar" || !Valid("en") || Valid("fr") {
		t.Fatal("T/Valid")
	}
}
