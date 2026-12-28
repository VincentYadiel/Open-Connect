# Imagen del server de Open Connect, con el agente de Windows adentro y, si está
# compiladas, las apps de Android (android/build-android.sh) y de Mac (agent/build-macos.sh,
# en una Mac).
# Contexto: la raíz del repo (ver docker-compose.yml).
#
#   docker build -f deploy/Dockerfile -t open-connect-server .

# 1. Agente de Windows (compilación cruzada con mingw-w64).
FROM rust:1.100-bookworm AS agent
RUN apt-get update \
 && apt-get install -y --no-install-recommends gcc-mingw-w64-x86-64 g++-mingw-w64-x86-64 \
 && rm -rf /var/lib/apt/lists/* \
 && rustup target add x86_64-pc-windows-gnu
ENV CARGO_TARGET_X86_64_PC_WINDOWS_GNU_LINKER=x86_64-w64-mingw32-gcc
WORKDIR /src
COPY agent/ ./
# Clave de respaldo para agentes sin la suya (opcional; ver agent/src/update.rs).
ARG OC_UPDATE_PUBKEY=
RUN --mount=type=cache,target=/usr/local/cargo/registry \
    --mount=type=cache,target=/src/target \
    OC_UPDATE_PUBKEY="$OC_UPDATE_PUBKEY" cargo build --release --target x86_64-pc-windows-gnu \
 && mkdir -p /out \
 && cp target/x86_64-pc-windows-gnu/release/OpenConnect.exe /out/ \
 && sed -n 's/^version = "\(.*\)"/\1/p' Cargo.toml | head -1 > /out/OpenConnect.exe.version \
 && if [ -f dist/OpenConnect-mac.zip ]; then install -m 644 dist/OpenConnect-mac.zip /out/; fi

# 2. Server Go.
FROM golang:1.27.5-bookworm AS build
WORKDIR /src
COPY server/go.mod server/go.sum ./
RUN go mod download
COPY server/ ./
RUN CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server
# App de Android genérica: el server le pone la marca y la firma con su clave.
COPY android/ /android/
RUN mkdir -p /out/app \
 && if [ -f /android/build/OpenConnect.apk ]; then install -m 644 /android/build/OpenConnect.apk /out/app/; fi

# 3. Imagen final: distroless, sin shell, usuario no root.
FROM gcr.io/distroless/static-debian12:nonroot
COPY --from=build /out/server /server
COPY --from=agent /out/ /agent/
COPY --from=build /out/app/ /agent/
USER nonroot:nonroot
EXPOSE 8080
ENTRYPOINT ["/server"]
CMD ["serve"]
