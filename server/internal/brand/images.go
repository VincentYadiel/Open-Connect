package brand

import (
	"bytes"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp" // solo decodifica: lo subido se vuelve a codificar como PNG o JPG
)

// Imágenes de la marca. Lo que sube el administrador se decodifica y se vuelve a
// codificar (PNG para el logo y el ícono, JPG para el fondo): nunca se sirven los
// bytes originales, así un archivo «políglota» no llega al navegador ni al agente.
// Solo PNG, JPG y WebP (mapas de bits): un SVG puede llevar scripts.

const (
	// MaxUploadBytes es el tamaño máximo de una imagen subida.
	MaxUploadBytes = 5 << 20
	maxSide        = 8000
	maxPixels      = 40_000_000
	logoMaxSide    = 512
	bgMaxSide      = 2560

	// Límites que la consola muestra junto a «Subir».
	MaxSide           = maxSide
	LogoMaxSide       = logoMaxSide
	BackgroundMaxSide = bgMaxSide
)

// ErrImage es el error para cualquier archivo que no sea una imagen aceptable.
var ErrImage = errors.New("la imagen debe ser PNG, JPG o WebP (hasta 5 MB y 8000 píxeles por lado)")

func decode(data []byte) (image.Image, error) {
	if len(data) == 0 || len(data) > MaxUploadBytes {
		return nil, ErrImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg" && format != "webp") {
		return nil, ErrImage
	}
	// Se revisa el tamaño antes de decodificar (una imagen chica en bytes puede
	// declarar millones de píxeles).
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > maxSide || cfg.Height > maxSide || cfg.Width*cfg.Height > maxPixels {
		return nil, ErrImage
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, ErrImage
	}
	return img, nil
}

// fit reduce la imagen para que su lado mayor no pase de max (nunca la agranda).
func fit(img image.Image, max int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= max && h <= max {
		return img
	}
	if w >= h {
		h = h * max / w
		w = max
	} else {
		w = w * max / h
		h = max
	}
	dst := image.NewNRGBA(image.Rect(0, 0, max1(w), max1(h)))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

func max1(v int) int {
	if v < 1 {
		return 1
	}
	return v
}

// Logo procesa un logo subido: PNG de hasta 512 píxeles por lado.
func Logo(data []byte) (pngBytes []byte, img image.Image, err error) {
	src, err := decode(data)
	if err != nil {
		return nil, nil, err
	}
	img = fit(src, logoMaxSide)
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, nil, err
	}
	return buf.Bytes(), img, nil
}

// Background procesa un fondo subido: JPG de hasta 2560 píxeles por lado
// (la transparencia queda sobre blanco).
func Background(data []byte) ([]byte, error) {
	src, err := decode(data)
	if err != nil {
		return nil, err
	}
	img := fit(src, bgMaxSide)
	flat := image.NewRGBA(img.Bounds())
	draw.Draw(flat, flat.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(flat, flat.Bounds(), img, img.Bounds().Min, draw.Over)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, flat, &jpeg.Options{Quality: 85}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// AndroidIcon arma el ícono de la app de Android (PNG de 192 píxeles) a partir del
// logo ya procesado (PNG): centrado en un cuadrado transparente.
func AndroidIcon(logoPNG []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(logoPNG))
	if err != nil {
		return nil, ErrImage
	}
	b := img.Bounds()
	side := max1(max(b.Dx(), b.Dy()))
	sq := image.NewNRGBA(image.Rect(0, 0, side, side))
	off := image.Pt((side-b.Dx())/2, (side-b.Dy())/2)
	draw.Draw(sq, image.Rectangle{Min: off, Max: off.Add(b.Size())}, img, b.Min, draw.Src)
	const n = 192
	dst := image.NewNRGBA(image.Rect(0, 0, n, n))
	draw.CatmullRom.Scale(dst, dst.Bounds(), sq, sq.Bounds(), draw.Src, nil)
	var buf bytes.Buffer
	if err := png.Encode(&buf, dst); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// iconSizes son los tamaños del .ico del agente (bandeja, Aplicaciones, alta resolución).
var iconSizes = []int{16, 24, 32, 48, 256}

// ICO arma un ícono de Windows a partir del logo: lo centra en un cuadrado
// transparente y guarda cada tamaño como PNG (formato aceptado desde Windows Vista).
func ICO(img image.Image) ([]byte, error) {
	b := img.Bounds()
	side := max1(max(b.Dx(), b.Dy()))
	sq := image.NewNRGBA(image.Rect(0, 0, side, side))
	off := image.Pt((side-b.Dx())/2, (side-b.Dy())/2)
	draw.Draw(sq, image.Rectangle{Min: off, Max: off.Add(b.Size())}, img, b.Min, draw.Src)

	var images [][]byte
	for _, n := range iconSizes {
		dst := image.NewNRGBA(image.Rect(0, 0, n, n))
		draw.CatmullRom.Scale(dst, dst.Bounds(), sq, sq.Bounds(), draw.Src, nil)
		var buf bytes.Buffer
		if err := png.Encode(&buf, dst); err != nil {
			return nil, err
		}
		images = append(images, buf.Bytes())
	}

	var out bytes.Buffer
	_ = binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(images))}) // reservado, tipo ícono, cantidad
	offset := 6 + 16*len(images)
	for i, n := range iconSizes {
		dim := uint8(n)
		if n >= 256 {
			dim = 0 // 0 = 256
		}
		out.Write([]byte{dim, dim, 0, 0})                             // ancho, alto, paleta, reservado
		_ = binary.Write(&out, binary.LittleEndian, [2]uint16{1, 32}) // planos, bits por píxel
		_ = binary.Write(&out, binary.LittleEndian, [2]uint32{uint32(len(images[i])), uint32(offset)})
		offset += len(images[i])
	}
	for _, im := range images {
		out.Write(im)
	}
	return out.Bytes(), nil
}
