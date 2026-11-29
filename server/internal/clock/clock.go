// Package clock abstrae el reloj para poder probar vencimientos con un reloj falso.
package clock

import (
	"sync"
	"time"
)

// Clock devuelve la hora actual.
type Clock interface {
	Now() time.Time
}

// Real usa time.Now.
type Real struct{}

// Now devuelve la hora real en UTC.
func (Real) Now() time.Time { return time.Now().UTC() }

// Fake es un reloj manual para pruebas. Es seguro para uso concurrente.
type Fake struct {
	mu sync.Mutex
	t  time.Time
}

// NewFake crea un reloj falso en el instante t.
func NewFake(t time.Time) *Fake { return &Fake{t: t.UTC()} }

// Now devuelve la hora del reloj falso.
func (f *Fake) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

// Advance adelanta el reloj d.
func (f *Fake) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = f.t.Add(d)
}
