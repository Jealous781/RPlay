.PHONY: all chiaki web build build-mock test docker clean

# Version shown in the UI and by `rplay --version`.
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
# Where users of your server can get this build's source (AGPL section 13).
SOURCE_URL ?=
GO_LDFLAGS := -X main.version=$(VERSION) -X main.sourceURL=$(SOURCE_URL)

CHIAKI_SRC := third_party/chiaki-ng
CHIAKI_PATCH := patches/chiaki-ng-adaptive.patch
CHIAKI_STAGE_SRC := build/chiaki-src
CHIAKI_BUILD := build/chiaki
CHIAKI_STAGE := $(CHIAKI_BUILD)/stage-lib

CHIAKI_CMAKE_FLAGS := \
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
	-DBUILD_SHARED_LIBS=OFF

all: build

chiaki: $(CHIAKI_STAGE)/libchiaki.a

$(CHIAKI_STAGE)/libchiaki.a: $(CHIAKI_PATCH)
	rm -rf $(CHIAKI_STAGE_SRC)
	mkdir -p $(dir $(CHIAKI_STAGE_SRC))
	cp -a $(CHIAKI_SRC) $(CHIAKI_STAGE_SRC)
	git -C $(CHIAKI_STAGE_SRC) apply "$(CURDIR)/$(CHIAKI_PATCH)"
	cmake -S $(CHIAKI_STAGE_SRC) -B $(CHIAKI_BUILD) $(CHIAKI_CMAKE_FLAGS)
	cmake --build $(CHIAKI_BUILD) --parallel
	mkdir -p $(CHIAKI_STAGE)
	find $(CHIAKI_BUILD) -path $(CHIAKI_STAGE) -prune -o -name '*.a' -type f -exec cp -f {} $(CHIAKI_STAGE)/ \;

web:
	cd web && npm ci && npm run build

build: chiaki web
	mkdir -p bin
	CGO_ENABLED=1 go build -tags chiaki -ldflags "$(GO_LDFLAGS)" -o bin/rplay ./cmd/rplay

build-mock: web
	mkdir -p bin
	go build -ldflags "$(GO_LDFLAGS)" -o bin/rplay-mock ./cmd/rplay

test:
	go vet ./cmd/... ./internal/... ./web/...
	go test ./cmd/... ./internal/... ./web/...
	@if [ -f "$(CHIAKI_STAGE)/libchiaki.a" ]; then \
		CGO_ENABLED=1 go test -tags chiaki ./cmd/... ./internal/... ./web/...; \
	fi

docker:
	docker build --build-arg VERSION=$(VERSION) --build-arg SOURCE_URL=$(SOURCE_URL) -t rplay:latest .

clean:
	rm -rf bin build web/dist
