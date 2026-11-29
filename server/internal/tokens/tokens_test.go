package tokens

import "testing"

func TestNewAndHash(t *testing.T) {
	a, _ := New()
	b, _ := New()
	if a == b || len(a) != 43 {
		t.Fatalf("tokens: %q %q", a, b)
	}
	ha, err := Hash(a)
	if err != nil || len(ha) != 32 {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "corto", a + "x", a[:42] + "!"} {
		if _, err := Hash(bad); err == nil {
			t.Errorf("%q debía rechazarse", bad)
		}
	}
}
