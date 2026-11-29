//! Cuadros de pantalla en BGRA: dibujo del cursor y codificación JPEG.

use jpeg_encoder::{ColorType, Encoder};

/// Imagen BGRA de 32 bits por píxel, filas contiguas sin relleno.
pub struct Frame {
    pub width: u32,
    pub height: u32,
    pub bgra: Vec<u8>,
}

impl Frame {
    pub fn new(width: u32, height: u32) -> Self {
        Frame {
            width,
            height,
            bgra: vec![0; (width * height * 4) as usize],
        }
    }

    /// Copia desde un búfer con `pitch` bytes por fila (como devuelven DXGI/GDI).
    pub fn from_pitched(width: u32, height: u32, src: &[u8], pitch: usize) -> Self {
        let row = (width * 4) as usize;
        let mut bgra = Vec::with_capacity(row * height as usize);
        for y in 0..height as usize {
            bgra.extend_from_slice(&src[y * pitch..y * pitch + row]);
        }
        Frame {
            width,
            height,
            bgra,
        }
    }

    fn put(&mut self, x: i32, y: i32, b: u8, g: u8, r: u8) {
        if x < 0 || y < 0 || x >= self.width as i32 || y >= self.height as i32 {
            return;
        }
        let i = ((y as u32 * self.width + x as u32) * 4) as usize;
        self.bgra[i] = b;
        self.bgra[i + 1] = g;
        self.bgra[i + 2] = r;
        self.bgra[i + 3] = 255;
    }

    /// Dibuja una flecha simple (blanca con borde negro) con la punta en (x, y).
    /// Ni DXGI ni BitBlt incluyen el cursor en la captura.
    pub fn draw_cursor(&mut self, x: i32, y: i32) {
        const H: i32 = 18;
        for dy in 0..H {
            let w = dy * 2 / 3;
            for dx in 0..=w {
                let border = dx == 0 || dx == w || dy == H - 1;
                let (b, g, r) = if border { (0, 0, 0) } else { (255, 255, 255) };
                self.put(x + dx, y + dy, b, g, r);
            }
        }
    }

    /// Codifica a JPEG (calidad 1..100).
    pub fn to_jpeg(&self, quality: u8) -> Result<Vec<u8>, String> {
        let mut out = Vec::with_capacity(self.bgra.len() / 10);
        let enc = Encoder::new(&mut out, quality.clamp(1, 100));
        enc.encode(
            &self.bgra,
            self.width as u16,
            self.height as u16,
            ColorType::Bgra,
        )
        .map_err(|e| e.to_string())?;
        Ok(out)
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn jpeg_has_markers() {
        let mut f = Frame::new(64, 48);
        f.draw_cursor(10, 10);
        f.draw_cursor(60, 45); // recortado en el borde, sin pánico
        f.draw_cursor(-5, -5);
        let j = f.to_jpeg(60).unwrap();
        assert_eq!(&j[..2], &[0xFF, 0xD8]);
        assert_eq!(&j[j.len() - 2..], &[0xFF, 0xD9]);
    }

    #[test]
    fn pitched_copy() {
        // 2x2 con 4 bytes de relleno por fila.
        let src: Vec<u8> = (0..24).collect();
        let f = Frame::from_pitched(2, 2, &src, 12);
        assert_eq!(
            f.bgra,
            vec![0, 1, 2, 3, 4, 5, 6, 7, 12, 13, 14, 15, 16, 17, 18, 19]
        );
    }
}
