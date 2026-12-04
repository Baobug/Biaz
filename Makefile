.PHONY: dev web build test test-go test-web test-integration android

dev:
	go run ./cmd/baiz

web:
	npm --prefix web run dev

android:
	python3 android-capture/build.py

build:
	python3 android-capture/build.py --check
	npm --prefix web run build
	go build -o bin/baiz ./cmd/baiz

test: test-go test-web test-integration

test-go:
	go test -race ./...

test-web:
	npm --prefix web test
	npm --prefix web run build

test-integration:
	go build -o bin/baiz ./cmd/baiz
	python3 scripts/smoke.py

.PHONY: package
package:
	python3 scripts/build.py --package
