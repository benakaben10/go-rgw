# Moi thao tac dev chay trong container (image go-rgw/dev: Go 1.27 + librados 19.2.7).
DOCKER ?= sudo docker
COMPOSE ?= $(DOCKER) compose
RUN = $(DOCKER) run --rm -v $(CURDIR):/src -v go-rgw-gomod:/go/pkg/mod -v go-rgw-gocache:/root/.cache/go-build -e GOMODCACHE=/go/pkg/mod -w /src
DEVRUN = $(COMPOSE) exec -T dev

.PHONY: dev-image tidy test vet build cluster-up cluster-down cluster-reset itest image test-tools ceph-src
dev-image:            ; $(DOCKER) build -f build/dev.Dockerfile -t go-rgw/dev:latest build/
tidy:                 ; $(RUN) go-rgw/dev:latest go mod tidy
test:                 ; $(RUN) go-rgw/dev:latest go test ./...
vet:                  ; $(RUN) go-rgw/dev:latest go vet ./...
build:                ; $(RUN) go-rgw/dev:latest go build -o bin/packgw ./cmd/packgw
cluster-up:           ; $(COMPOSE) up -d --wait ceph dev
cluster-down:         ; $(COMPOSE) down
cluster-reset:        ; $(COMPOSE) down -v
itest: cluster-up     ; $(DEVRUN) go test -tags integration -count=1 ./...
image:                ; $(DOCKER) build -f build/Dockerfile -t go-rgw/packgw:dev .
# Cong cu thu tai/kiem tra chay tren may bat ky (Go thuan, khong can librados).
test-tools:           ; $(RUN) -e CGO_ENABLED=0 go-rgw/dev:latest sh -c 'go build -o bin/s3bench ./tools/s3bench && go build -o bin/chunkdiff ./tools/chunkdiff'
# Ma nguon Ceph 19.2.7 de doc doi chieu (khong dua vao git).
ceph-src:             ; git clone --depth 1 --branch v19.2.7 https://github.com/ceph/ceph.git third_party/ceph-v19.2.7
