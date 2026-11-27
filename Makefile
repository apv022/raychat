# Raychat. Standard library Go and Sol's SDK only; no Node, no build step for the UI.

GO ?= go
EXE := $(shell $(GO) env GOEXE)

.PHONY: check build dev browser-test package apk clean

# gofmt + go vet (Linux, Windows, macOS) + tests with -race. Must pass before a change is done.
check:
	@out=$$(gofmt -l $$(git ls-files -co --exclude-standard '*.go')); if [ -n "$$out" ]; then echo "gofmt needed:"; echo "$$out"; exit 1; fi
	$(GO) vet ./...
	GOOS=windows $(GO) vet ./...
	GOOS=darwin $(GO) vet ./...
	$(GO) test -race ./...

# bin/raychat, the Sol app.
build:
	$(GO) build -trimpath -o bin/raychat$(EXE) ./cmd/raychat

# The UI against an in-memory Sol: Alice and Bob in two windows, Carol not set up.
dev:
	$(GO) run ./cmd/raychat-dev

# Every */test/index.html in headless Firefox ($$SOL_BROWSER, else ~/.local/opt/firefox).
browser-test:
	$(GO) run ./cmd/browsertest

# build/raychat-app/: a directory `sol app install build/raychat-app` accepts: app.json, the
# raychat binary its exec names, and icon.svg. Cross-build with GOOS/GOARCH; for Windows the
# exec of the copied app.json becomes raychat.exe.
package:
	mkdir -p build/raychat-app
	$(GO) build -trimpath -o build/raychat-app/raychat$(EXE) ./cmd/raychat
	sed 's/"exec": "raychat"/"exec": "raychat$(EXE)"/' app.json > build/raychat-app/app.json
	cp ui/icon.svg build/raychat-app/icon.svg
	@echo "Install with: sol app install build/raychat-app"

# android/build/raychat.apk: the Go program as libraychat.so in an APK that connects to Sol.
apk:
	android/build.sh

clean:
	rm -rf bin build android/build
