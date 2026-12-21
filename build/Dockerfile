# Image runtime cua gateway: build bang cgo voi librados-devel 19.2.7, chay tren image Ceph cung phien ban.
FROM golang:1.27 AS go

FROM quay.io/ceph/ceph:v19.2.7 AS build
RUN printf '[ceph-19.2.7]\nname=Ceph 19.2.7\nbaseurl=https://download.ceph.com/rpm-19.2.7/el9/$basearch\nenabled=1\ngpgcheck=1\ngpgkey=https://download.ceph.com/keys/release.asc\n' \
      > /etc/yum.repos.d/ceph-19.2.7.repo \
 && dnf install -y --setopt=install_weak_deps=False librados-devel-19.2.7-0.el9 gcc && dnf clean all
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=1 GOTOOLCHAIN=local GOFLAGS=-buildvcs=false
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/root/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
COPY tools ./tools

# CI: go vet (ca code integration) va unit test, bien dich voi dung librados cua image.
FROM build AS test
RUN --mount=type=cache,target=/root/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go vet ./... && go vet -tags integration ./... && go test -count=1 ./...

FROM build AS bin
RUN --mount=type=cache,target=/root/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/packgw ./cmd/packgw \
 && go build -trimpath -ldflags="-s -w" -o /out/packgw-rebuild ./tools/rebuild

FROM quay.io/ceph/ceph:v19.2.7
COPY --from=bin /out/packgw /out/packgw-rebuild /usr/local/bin/
USER ceph
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/packgw"]
CMD ["-config", "/etc/packgw/packgw.yaml"]
