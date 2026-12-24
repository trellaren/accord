.PHONY: build test dev-server dev-web docker

# A single binary with the web client inside.
build: web/node_modules
	cd web && npm run build
	cd server && CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o ../accord ./cmd/accord

test: web/node_modules
	cd server && go vet ./... && go test ./...
	cd web && npm run typecheck && npm test

# Run these two side by side, then open http://localhost:5173
dev-server:
	cd server && ACCORD_DEV=true go run ./cmd/accord

dev-web: web/node_modules
	cd web && npm run dev

docker:
	docker build -t accord .

web/node_modules: web/package-lock.json
	cd web && npm ci
	touch web/node_modules
