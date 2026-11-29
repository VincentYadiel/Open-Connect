//! Pruebas con datos aleatorios de todo lo que el agente recibe de afuera: el overlay
//! de su propio .exe, los mensajes del servidor (sesión y presencia), los marcos de
//! archivos y la marca. No deben entrar en pánico, y lo que aceptan cumple sus reglas.
//! (cargo-fuzz necesita Rust nightly; esto corre con `cargo test`.)

use crate::{brand, device, overlay, protocol, transfers};

/// Generador simple y reproducible (xorshift64*).
struct Rng(u64);

impl Rng {
    fn next(&mut self) -> u64 {
        self.0 ^= self.0 >> 12;
        self.0 ^= self.0 << 25;
        self.0 ^= self.0 >> 27;
        self.0.wrapping_mul(0x2545_F491_4F6C_DD1D)
    }
    fn below(&mut self, n: usize) -> usize {
        (self.next() % n.max(1) as u64) as usize
    }
    /// Muta una muestra válida: cambia, borra, inserta o corta bytes.
    fn mutate(&mut self, seed: &[u8]) -> Vec<u8> {
        let mut v = seed.to_vec();
        for _ in 0..1 + self.below(6) {
            match self.below(5) {
                0 if !v.is_empty() => {
                    let i = self.below(v.len());
                    v[i] = self.next() as u8;
                }
                1 if !v.is_empty() => {
                    let i = self.below(v.len());
                    v.remove(i);
                }
                2 => {
                    let i = self.below(v.len() + 1);
                    let interesting = [b'"', b'{', b'}', b'\\', b':', b',', 0, 0xff, b'9', b'-'];
                    v.insert(i, interesting[self.below(interesting.len())]);
                }
                3 => v.truncate(self.below(v.len() + 1)),
                _ => {
                    let n = self.below(64);
                    for _ in 0..n {
                        v.push(self.next() as u8);
                    }
                }
            }
        }
        v
    }
}

const ROUNDS: usize = 30_000;

#[test]
fn overlay_never_panics() {
    let mut r = Rng(0x0123_4567_89ab_cdef);
    let body =
        br#"{"v":1,"server":"https://ayuda.test","ticket":"t","update_key":"ab","brand":"Acme"}"#;
    let mut good = b"MZ".to_vec();
    good.extend_from_slice(body);
    good.extend_from_slice(&(body.len() as u32).to_le_bytes());
    good.extend_from_slice(overlay::MAGIC);
    assert!(overlay::parse(&good).is_ok());
    for _ in 0..ROUNDS {
        let data = r.mutate(&good);
        if let Ok(p) = overlay::parse(&data) {
            // Lo aceptado tiene un servidor válido.
            assert!(
                overlay::validate_server(&p.server).is_ok(),
                "{:?}",
                p.server
            );
        }
        let _ = overlay::exe_len(&data);
    }
}

#[test]
fn session_messages_never_panic() {
    let mut r = Rng(42);
    let seeds: [&[u8]; 6] = [
        br#"{"type":"state","state":"active","console":true,"operator":"Ana"}"#,
        br#"{"type":"input","kind":"mousemove","x":0.5,"y":0.25}"#,
        br#"{"type":"input","kind":"key","code":"KeyA","down":true}"#,
        br#"{"type":"fs_list","id":1,"path":"C:\\Users"}"#,
        br#"{"type":"fs_download","id":2,"path":"C:\\a.txt"}"#,
        br#"{"type":"ended","reason":"operator"}"#,
    ];
    for _ in 0..ROUNDS {
        let pick = r.below(seeds.len());
        let data = r.mutate(seeds[pick]);
        let _ = serde_json::from_slice::<protocol::ServerMsg>(&data);
        let _ = serde_json::from_slice::<protocol::Input>(&data).map(|i| i.action());
    }
}

#[test]
fn presence_messages_never_panic() {
    let mut r = Rng(7);
    let seeds: [&[u8]; 5] = [
        br#"{"type":"connect","session_id":"x","ws_url":"wss://a/ws/agent","ws_token":"t","operator":"Ana"}"#,
        br#"{"type":"update","version":"1.0.0","sha256":"ab","sig":"cd","url":"https://a/api/device/agent","token":"t"}"#,
        br#"{"type":"brand","name":"Acme","icon_sha256":""}"#,
        br#"{"type":"move","server":"https://nuevo.test"}"#,
        br#"{"type":"challenge","nonce":"abc"}"#,
    ];
    for _ in 0..ROUNDS {
        let pick = r.below(seeds.len());
        let data = r.mutate(seeds[pick]);
        device::fuzz_presence_message(&data);
    }
}

#[test]
fn file_frames_never_panic() {
    let mut r = Rng(99);
    let mut good = vec![0u8; 13];
    good[0] = transfers::CHAN_FILE;
    good.extend_from_slice(b"datos");
    for _ in 0..ROUNDS {
        let data = r.mutate(&good);
        if let Some((_, _, chunk)) = transfers::parse_frame(&data) {
            assert!(chunk.len() <= data.len());
        }
    }
}

#[test]
fn brand_messages_never_panic() {
    let mut r = Rng(1234);
    for _ in 0..ROUNDS {
        let name = String::from_utf8_lossy(&r.mutate(b"Soporte Acme")).into_owned();
        let sha = String::from_utf8_lossy(
            &r.mutate(b"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"),
        )
        .into_owned();
        if let Ok(b) = brand::Brand::from_msg(&name, &sha) {
            assert!(brand::valid_name(&b.name));
            assert!(b.icon_sha256.is_empty() || b.icon_sha256.len() == 64);
        }
        let icon = r.mutate(&[0, 0, 1, 0, 1, 0]);
        let _ = brand::check_icon(&icon, &sha);
    }
}
