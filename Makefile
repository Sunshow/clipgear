APP_NAME := ClipGear
BINARY := bin/clipgear
APP_BUNDLE := build/bin/$(APP_NAME).app

.PHONY: all frontend build app install test test-race clean

all: app

frontend:
	pnpm --dir frontend build

build: frontend
	@mkdir -p bin
	go build -trimpath -o $(BINARY) ./cmd/desktop

app: build
	@rm -rf "$(APP_BUNDLE)"
	@mkdir -p "$(APP_BUNDLE)/Contents/MacOS" "$(APP_BUNDLE)/Contents/Resources"
	@cp "$(BINARY)" "$(APP_BUNDLE)/Contents/MacOS/clipgear"
	@cp build/darwin/Info.plist "$(APP_BUNDLE)/Contents/Info.plist"
	go run build/darwin/gen_icon.go "$(APP_BUNDLE)/Contents/Resources/AppIcon.icns"
	codesign --force --deep --sign - "$(APP_BUNDLE)"

install: app
	@rm -rf "/Applications/$(APP_NAME).app"
	@cp -R "$(APP_BUNDLE)" "/Applications/$(APP_NAME).app"
	@echo "Installed to /Applications/$(APP_NAME).app"

test:
	pnpm --dir frontend test
	pnpm --dir frontend build
	go test -count=1 ./...

test-race: frontend
	go test -race -count=1 ./...

clean:
	rm -rf bin build/bin frontend/dist
