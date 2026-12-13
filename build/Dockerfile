# Image runtime cua gateway: build bang cgo voi librados-devel 19.2.7, chay tren image Ceph cung phien ban.
FROM golang:1.27 AS go

FROM quay.io/ceph/ceph:v19.2.7 AS build
RUN printf '[ceph-19.2.7]\nname=Ceph 19.2.7\nbaseurl=https://download.ceph.com/rpm-19.2.7/el9/x86_64\nenabled=1\ngpgcheck=1\ngpgkey=https://download.ceph.com/keys/release.asc\n' \
      > /etc/yum.repos.d/ceph-19.2.7.repo \
 && dnf install -y --setopt=install_weak_deps=False librados-devel-19.2.7-0.el9 gcc && dnf clean all
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:$PATH CGO_ENABLED=1 GOTOOLCHAIN=local GOFLAGS=-buildvcs=false
WORKDIR /src
COPY go.mod go.sum ./
RUN --mount=type=cache,target=/root/go/pkg/mod go mod download
COPY cmd ./cmd
COPY internal ./internal
RUN --mount=type=cache,target=/root/go/pkg/mod --mount=type=cache,target=/root/.cache/go-build \
    go build -trimpath -ldflags="-s -w" -o /out/packgw ./cmd/packgw

FROM quay.io/ceph/ceph:v19.2.7
COPY --from=build /out/packgw /usr/local/bin/packgw
USER ceph
EXPOSE 8080
ENTRYPOINT ["/usr/local/bin/packgw"]
CMD ["-config", "/etc/packgw/packgw.yaml"]
