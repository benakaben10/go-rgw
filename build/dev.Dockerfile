# Moi truong dev: Go 1.27 + librados-devel khop dung Ceph 19.2.7 cua image nen.
FROM golang:1.27 AS go

FROM quay.io/ceph/ceph:v19.2.7
RUN printf '[ceph-19.2.7]\nname=Ceph 19.2.7\nbaseurl=https://download.ceph.com/rpm-19.2.7/el9/x86_64\nenabled=1\ngpgcheck=1\ngpgkey=https://download.ceph.com/keys/release.asc\n' \
      > /etc/yum.repos.d/ceph-19.2.7.repo \
 && dnf install -y --setopt=install_weak_deps=False librados-devel-19.2.7-0.el9 gcc git make \
 && dnf clean all && rm -rf /var/cache/dnf
COPY --from=go /usr/local/go /usr/local/go
ENV PATH=/usr/local/go/bin:/root/go/bin:$PATH \
    CGO_ENABLED=1 \
    GOTOOLCHAIN=local \
    GOFLAGS=-buildvcs=false
WORKDIR /src
