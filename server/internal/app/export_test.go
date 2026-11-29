package app

import "time"

// SetNotifyRetries cambia las esperas entre reintentos de los avisos (pruebas).
func SetNotifyRetries(d ...time.Duration) func() {
	old := notifyRetries
	notifyRetries = d
	return func() { notifyRetries = old }
}
