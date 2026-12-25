APP_NAME := ClipGear
VERSION ?= 0.9.0
CLEAN_VERSION := $(patsubst v%,%,$(VERSION))
UNAME_S := $(shell uname -s)
HOST_ARCH := $(shell uname -m)
BINARY := bin/clipgear
APP_BUNDLE := build/bin/$(APP_NAME).app
ICON_CACHE := build/bin/AppIcon.icns
WIN_ICON_CACHE := build/bin/ClipGear.ico
LINUX_ICON_CACHE := build/bin/com.sunshow.clipgear.png
FRONTEND_STAMP := frontend/node_modules/.modules.yaml
CODESIGN_IDENTITY ?=
NOTARY_PROFILE ?=
BUILD_TAGS ?=
GO_BUILD_TAGS := $(if $(strip $(BUILD_TAGS)),-tags "$(BUILD_TAGS)",)

SHA256_CMD := $(shell command -v sha256sum >/dev/null 2>&1 && echo "sha256sum" || echo "shasum -a 256")

.PHONY: all deps frontend build build-server app run dmg dmg-all windows windows-all linux linux-all install uninstall test test-race clean

ifeq ($(UNAME_S),Linux)
all: build
else
all: app
endif

$(FRONTEND_STAMP): frontend/package.json frontend/pnpm-lock.yaml
	pnpm --dir frontend install --frozen-lockfile
	@touch "$(FRONTEND_STAMP)"

deps: $(FRONTEND_STAMP)
	go mod download

frontend: $(FRONTEND_STAMP)
	VITE_APP_VERSION="$(CLEAN_VERSION)" pnpm --dir frontend build

build: frontend
	@mkdir -p bin
	go build $(GO_BUILD_TAGS) -trimpath -ldflags="-s -w -X clipgear/pkg/model.Version=$(CLEAN_VERSION)" -o $(BINARY) ./cmd/desktop

build-server:
	@mkdir -p bin
	CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o bin/clipgear-server ./cmd/server

app: build
	@rm -rf "$(APP_BUNDLE)"
	@mkdir -p "$(APP_BUNDLE)/Contents/MacOS" "$(APP_BUNDLE)/Contents/Resources"
	@cp "$(BINARY)" "$(APP_BUNDLE)/Contents/MacOS/clipgear"
	@cp build/darwin/Info.plist "$(APP_BUNDLE)/Contents/Info.plist"
	@/usr/libexec/PlistBuddy -c "Set :CFBundleShortVersionString $(CLEAN_VERSION)" "$(APP_BUNDLE)/Contents/Info.plist"
	@/usr/libexec/PlistBuddy -c "Set :CFBundleVersion $(CLEAN_VERSION)" "$(APP_BUNDLE)/Contents/Info.plist"
	go run build/darwin/gen_icon.go "$(APP_BUNDLE)/Contents/Resources/AppIcon.icns"
	CODESIGN_IDENTITY="$(CODESIGN_IDENTITY)" bash build/darwin/sign_app.sh "$(APP_BUNDLE)"

ifeq ($(UNAME_S),Linux)
run: build
	./$(BINARY)
else
run: app
	open "$(APP_BUNDLE)"
endif

dmg: frontend
	@mkdir -p build/bin
	go run build/darwin/gen_icon.go "$(ICON_CACHE)"
	CODESIGN_IDENTITY="$(CODESIGN_IDENTITY)" NOTARY_PROFILE="$(NOTARY_PROFILE)" \
		bash build/darwin/package_dmg.sh "$(HOST_ARCH)" "$(CLEAN_VERSION)" "$(ICON_CACHE)"
	@rm -f "$(ICON_CACHE)"

dmg-all: frontend
	@mkdir -p build/bin
	go run build/darwin/gen_icon.go "$(ICON_CACHE)"
	CODESIGN_IDENTITY="$(CODESIGN_IDENTITY)" NOTARY_PROFILE="$(NOTARY_PROFILE)" \
		bash build/darwin/package_dmg.sh arm64 "$(CLEAN_VERSION)" "$(ICON_CACHE)"
	CODESIGN_IDENTITY="$(CODESIGN_IDENTITY)" NOTARY_PROFILE="$(NOTARY_PROFILE)" \
		bash build/darwin/package_dmg.sh x64 "$(CLEAN_VERSION)" "$(ICON_CACHE)"
	@rm -f "$(ICON_CACHE)"
	cd build/bin && $(SHA256_CMD) ClipGear_$(CLEAN_VERSION)_* > checksums.txt
	@cat build/bin/checksums.txt

windows: frontend
	@mkdir -p build/bin
	go run build/windows/gen_winres.go -ico "$(WIN_ICON_CACHE)"
	bash build/windows/package_windows.sh "$(HOST_ARCH)" "$(CLEAN_VERSION)" "$(WIN_ICON_CACHE)"
	@rm -f "$(WIN_ICON_CACHE)"

windows-all: frontend
	@mkdir -p build/bin
	go run build/windows/gen_winres.go -ico "$(WIN_ICON_CACHE)"
	bash build/windows/package_windows.sh x64 "$(CLEAN_VERSION)" "$(WIN_ICON_CACHE)"
	bash build/windows/package_windows.sh arm64 "$(CLEAN_VERSION)" "$(WIN_ICON_CACHE)"
	@rm -f "$(WIN_ICON_CACHE)"
	cd build/bin && $(SHA256_CMD) ClipGear_$(CLEAN_VERSION)_* > checksums.txt
	@cat build/bin/checksums.txt

linux: frontend
	@mkdir -p build/bin
	go run build/linux/gen_icon.go -size 256 "$(LINUX_ICON_CACHE)"
	BUILD_TAGS="$(BUILD_TAGS)" bash build/linux/package_linux.sh "$(HOST_ARCH)" "$(CLEAN_VERSION)" "$(LINUX_ICON_CACHE)"
	@rm -f "$(LINUX_ICON_CACHE)"

linux-all: frontend
	@mkdir -p build/bin
	go run build/linux/gen_icon.go -size 256 "$(LINUX_ICON_CACHE)"
	BUILD_TAGS="$(BUILD_TAGS)" bash build/linux/package_linux.sh x64 "$(CLEAN_VERSION)" "$(LINUX_ICON_CACHE)"
	BUILD_TAGS="$(BUILD_TAGS)" bash build/linux/package_linux.sh arm64 "$(CLEAN_VERSION)" "$(LINUX_ICON_CACHE)"
	@rm -f "$(LINUX_ICON_CACHE)"
	cd build/bin && $(SHA256_CMD) ClipGear_$(CLEAN_VERSION)_* > checksums.txt
	@cat build/bin/checksums.txt

ifeq ($(UNAME_S),Linux)
install: build
	@mkdir -p build/bin
	go run build/linux/gen_icon.go -size 256 "$(LINUX_ICON_CACHE)"
	DESTDIR="$(DESTDIR)" PREFIX="$(PREFIX)" bash build/linux/install.sh \
		--bin "$(BINARY)" \
		--desktop build/linux/com.sunshow.clipgear.desktop \
		--icon "$(LINUX_ICON_CACHE)"
	@rm -f "$(LINUX_ICON_CACHE)"

uninstall:
	DESTDIR="$(DESTDIR)" PREFIX="$(PREFIX)" bash build/linux/install.sh --uninstall
else
install: app
	@rm -rf "/Applications/$(APP_NAME).app"
	@cp -R "$(APP_BUNDLE)" "/Applications/$(APP_NAME).app"
	@echo "Installed to /Applications/$(APP_NAME).app"
endif

test: $(FRONTEND_STAMP)
	pnpm --dir frontend test
	node --test deploy/cloudflare/test/worker.spec.ts
	VITE_APP_VERSION="$(CLEAN_VERSION)" pnpm --dir frontend build
	go test -count=1 ./...

test-race: frontend
	go test -race -count=1 ./...

clean:
	rm -rf bin build/bin frontend/dist cmd/desktop/*.syso
