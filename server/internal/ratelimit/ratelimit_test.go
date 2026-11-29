package ratelimit

import (
	"fmt"
	"testing"
	"time"

	"soporte/server/internal/clock"
)

var t0 = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func TestLimitAndWindow(t *testing.T) {
	clk := clock.NewFake(t0)
	l := New(5, 15*time.Minute, clk)
	for i := 0; i < 5; i++ {
		if !l.Allowed("1.2.3.4") {
			t.Fatalf("intento %d bloqueado", i)
		}
		l.Fail("1.2.3.4")
	}
	if l.Allowed("1.2.3.4") {
		t.Fatal("el sexto intento debía bloquearse")
	}
	if !l.Allowed("5.6.7.8") {
		t.Fatal("otra IP no debía bloquearse")
	}
	if ra := l.RetryAfter("1.2.3.4"); ra != 15*time.Minute {
		t.Fatalf("retry-after %v", ra)
	}
	clk.Advance(15*time.Minute - time.Second)
	if l.Allowed("1.2.3.4") {
		t.Fatal("se desbloqueó antes de tiempo")
	}
	clk.Advance(time.Second)
	if !l.Allowed("1.2.3.4") {
		t.Fatal("no se desbloqueó al terminar la ventana")
	}
}

func TestReset(t *testing.T) {
	l := New(1, time.Minute, clock.NewFake(t0))
	l.Fail("u")
	if l.Allowed("u") {
		t.Fatal("debía bloquear")
	}
	l.Reset("u")
	if !l.Allowed("u") {
		t.Fatal("reset no funcionó")
	}
}

func TestPrune(t *testing.T) {
	clk := clock.NewFake(t0)
	l := New(3, time.Minute, clk)
	for i := 0; i < 100; i++ {
		l.Fail(fmt.Sprint(i))
	}
	clk.Advance(time.Minute)
	l.Prune()
	if l.Len() != 0 {
		t.Fatal(l.Len())
	}
}
