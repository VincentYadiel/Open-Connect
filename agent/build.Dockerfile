# Entorno de compilación cruzada del agente: Rust + mingw-w64 (x86_64-pc-windows-gnu).
FROM rust:1.100-bookworm
RUN apt-get update \
 && apt-get install -y --no-install-recommends gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64 \
 && rm -rf /var/lib/apt/lists/* \
 && rustup target add x86_64-pc-windows-gnu \
 && rustup component add clippy \
 && mkdir -p /cargo && chmod 1777 /cargo
ENV CARGO_HOME=/cargo \
    CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER=x86_64-w64-mingw32-gcc
WORKDIR /src
