# Stage 1: Build Svelte frontend bundle
FROM node:22-bookworm-slim AS web-builder
WORKDIR /app

COPY web/package*.json ./
RUN npm ci

COPY web/ ./
RUN npm run build

# Stage 2: Build static libchiaki and Go + CGo binary
FROM golang:1.27-bookworm AS chiaki-builder

RUN apt-get update && apt-get install -y --no-install-recommends \
	cmake \
	ninja-build \
	patch \
	build-essential \
	pkg-config \
	protobuf-compiler \
	python3 \
	python3-protobuf \
	libssl-dev \
	libopus-dev \
	libjson-c-dev \
	libminiupnpc-dev \
	libevent-dev \
	zlib1g-dev \
	&& rm -rf /var/lib/apt/lists/*

WORKDIR /src

COPY third_party/chiaki-ng ./build/chiaki-src
COPY patches ./patches

RUN patch -p1 -d build/chiaki-src < patches/chiaki-ng-adaptive.patch && \
	cmake -G Ninja -S build/chiaki-src -B build/chiaki \
	-DCMAKE_BUILD_TYPE=Release \
	-DCHIAKI_ENABLE_GUI=OFF \
	-DCHIAKI_ENABLE_CLI=OFF \
	-DCHIAKI_ENABLE_TESTS=OFF \
	-DCHIAKI_ENABLE_STEAMDECK_NATIVE=OFF \
	-DCHIAKI_ENABLE_STEAM_SHORTCUT=OFF \
	-DCHIAKI_ENABLE_SETSU=OFF \
	-DCHIAKI_ENABLE_SPEEX=OFF \
	-DCHIAKI_ENABLE_FFMPEG_DECODER=OFF \
	-DCHIAKI_ENABLE_PI_DECODER=OFF \
	-DBUILD_SHARED_LIBS=OFF && \
	cmake --build build/chiaki --parallel && \
	mkdir -p build/chiaki/stage-lib && \
	find build/chiaki -path build/chiaki/stage-lib -prune -o -name '*.a' -type f -exec cp -f {} build/chiaki/stage-lib/ \;

COPY go.mod go.sum* ./
RUN go mod download

COPY . .
COPY --from=web-builder /app/dist ./web/dist

# VERSION and SOURCE_URL are shown in the UI. SOURCE_URL is where users of the
# running server can get this build's source code (AGPL section 13).
ARG VERSION=dev
ARG SOURCE_URL=
RUN CGO_ENABLED=1 go build -tags chiaki \
	-ldflags="-s -w -X main.version=${VERSION} -X main.sourceURL=${SOURCE_URL}" \
	-o /out/rplay ./cmd/rplay

# Stage 3: Minimal runtime image
FROM debian:bookworm-slim AS runtime

RUN apt-get update && apt-get install -y --no-install-recommends \
	ca-certificates \
	libssl3 \
	libopus0 \
	libjson-c5 \
	libminiupnpc17 \
	libevent-2.1-7 \
	zlib1g \
	&& rm -rf /var/lib/apt/lists/*

RUN groupadd --system --gid 1000 rplay && \
	useradd --system --uid 1000 --gid 1000 --home-dir /data --create-home --shell /usr/sbin/nologin rplay && \
	chown -R rplay:rplay /data

COPY --from=chiaki-builder /out/rplay /usr/local/bin/rplay

USER rplay
WORKDIR /data
VOLUME ["/data"]

EXPOSE 8080 41642/udp 41643/tcp

ENTRYPOINT ["/usr/local/bin/rplay"]
CMD ["--listen", "127.0.0.1:8080", "--data-dir", "/data"]
