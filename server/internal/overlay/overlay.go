// Package overlay añade al final del .exe del agente los datos que necesita para
// conectarse (servidor y ticket de un solo uso), sin poner secretos en la URL.
// El instalador del acceso desatendido lleva, en lugar del ticket, un token de
// inscripción (también de un solo uso).
//
// Formato, al final del archivo:
//
//	[.exe original][payload JSON][uint32 LE: largo del payload][8 bytes: "SOPTKT01"]
package overlay

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
)

// Magic identifica el overlay.
const Magic = "SOPTKT01"

// MaxPayload es el tamaño máximo del payload.
const MaxPayload = 4096

const trailerLen = 4 + len(Magic)

// Payload son los datos para el agente.
type Payload struct {
	V      int    `json:"v"`
	Server string `json:"server"`           // ej. https://ayuda.example.com
	Ticket string `json:"ticket,omitempty"` // ticket de un solo uso (sesión con código)
	Enroll string `json:"enroll,omitempty"` // token de inscripción (instalador desatendido)
	// UpdateKey: clave pública (hex) con la que el agente verifica las actualizaciones
	// de este servidor. La guarda al instalarse.
	UpdateKey string `json:"update_key,omitempty"`
	// Brand: nombre de la marca propia. Solo se manda a agentes 0.10.0 o mayores
	// (los anteriores rechazan campos desconocidos).
	Brand string `json:"brand,omitempty"`
}

// ErrNotFound indica que el archivo no tiene overlay.
var ErrNotFound = errors.New("el archivo no tiene overlay")

// Build devuelve los bytes a añadir al final del .exe.
func Build(p Payload) ([]byte, error) {
	p.V = 1
	body, err := json.Marshal(p)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxPayload {
		return nil, errors.New("payload demasiado grande")
	}
	out := make([]byte, 0, len(body)+trailerLen)
	out = append(out, body...)
	out = binary.LittleEndian.AppendUint32(out, uint32(len(body)))
	out = append(out, Magic...)
	return out, nil
}

// Parse lee el overlay del final de un archivo completo.
func Parse(file []byte) (Payload, error) {
	var p Payload
	if len(file) < trailerLen || !bytes.Equal(file[len(file)-len(Magic):], []byte(Magic)) {
		return p, ErrNotFound
	}
	n := int(binary.LittleEndian.Uint32(file[len(file)-trailerLen:]))
	if n <= 0 || n > MaxPayload || n > len(file)-trailerLen {
		return p, errors.New("overlay con largo inválido")
	}
	body := file[len(file)-trailerLen-n : len(file)-trailerLen]
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&p); err != nil {
		return p, errors.New("overlay con JSON inválido")
	}
	if p.V != 1 || p.Server == "" || (p.Ticket == "" && p.Enroll == "") {
		return p, errors.New("overlay incompleto o de otra versión")
	}
	return p, nil
}
