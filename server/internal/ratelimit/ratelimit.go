// Package ratelimit cuenta fallos por clave en ventanas fijas, en memoria.
//
// Se usa para frenar fuerza bruta: se consulta Allowed antes de intentar y se llama
// Fail tras un fallo. La ventana empieza con el primer fallo y dura Window.
package ratelimit

import (
	"sync"
	"time"

	"soporte/server/internal/clock"
)

// maxKeys acota la memoria ante muchas IPs distintas.
const maxKeys = 100_000

// Limiter permite hasta Limit fallos por clave en cada ventana.
type Limiter struct {
	Limit  int
	Window time.Duration
	Clock  clock.Clock

	mu      sync.Mutex
	entries map[string]*entry
}

type entry struct {
	start time.Time
	count int
}

// New crea un limitador.
func New(limit int, window time.Duration, clk clock.Clock) *Limiter {
	return &Limiter{Limit: limit, Window: window, Clock: clk, entries: map[string]*entry{}}
}

// Allowed indica si la clave todavía puede intentar.
func (l *Limiter) Allowed(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.current(key)
	return e == nil || e.count < l.Limit
}

// RetryAfter devuelve cuánto falta para que la clave vuelva a estar permitida (0 si ya lo está).
func (l *Limiter) RetryAfter(key string) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.current(key)
	if e == nil || e.count < l.Limit {
		return 0
	}
	return e.start.Add(l.Window).Sub(l.Clock.Now())
}

// Fail registra un fallo para la clave.
func (l *Limiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.current(key)
	if e == nil {
		if len(l.entries) >= maxKeys {
			l.pruneLocked()
		}
		if len(l.entries) >= maxKeys {
			// Memoria llena de atacantes activos: no se agregan más claves, pero el
			// límite global (otra instancia) sigue frenando.
			return
		}
		e = &entry{start: l.Clock.Now()}
		l.entries[key] = e
	}
	e.count++
}

// Reset olvida los fallos de la clave (por ejemplo, tras un login correcto).
func (l *Limiter) Reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.entries, key)
}

// Prune borra las ventanas vencidas.
func (l *Limiter) Prune() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked()
}

// Len devuelve la cantidad de claves en memoria.
func (l *Limiter) Len() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func (l *Limiter) pruneLocked() {
	now := l.Clock.Now()
	for k, e := range l.entries {
		if !now.Before(e.start.Add(l.Window)) {
			delete(l.entries, k)
		}
	}
}

// current devuelve la entrada vigente o nil (y borra la vencida).
func (l *Limiter) current(key string) *entry {
	e, ok := l.entries[key]
	if !ok {
		return nil
	}
	if !l.Clock.Now().Before(e.start.Add(l.Window)) {
		delete(l.entries, key)
		return nil
	}
	return e
}
