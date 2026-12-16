#!/bin/bash
# CA noi bo + chung chi TLS cho cum thu (CHI dev): haproxy (truoc gateway) va rgw1..3 (RGW tu phuc vu TLS).
# Cung loai khoa cho moi dau: ECDSA P-256. Ket qua nam o dev/tls/out/ (khong vao git, xem .gitignore).
#   ca.crt                 client tin CA nay (s3bench -cacert)
#   haproxy.pem            chung chi + khoa cho HAProxy (bind :443 ssl crt)
#   rgwN.crt, rgwN.key     cho beast cua RGW (ssl_certificate, ssl_private_key)
# Chay lai khong ghi de file da co (xoa dev/tls/out de sinh lai). Khoa de 0644 vi container haproxy
# chay bang user thuong va doc qua bind mount; CA nay khong duoc dung o dau khac.
set -euo pipefail
OUT="$(cd "$(dirname "$0")" && pwd)/out"; mkdir -p "$OUT"; cd "$OUT"
DAYS=${DAYS:-825}
if [ ! -f ca.key ]; then
  openssl ecparam -name prime256v1 -genkey -noout -out ca.key
  openssl req -x509 -new -key ca.key -sha256 -days 3650 -subj "/CN=go-rgw dev CA" \
    -addext "basicConstraints=critical,CA:TRUE" -addext "keyUsage=critical,keyCertSign,cRLSign" -out ca.crt
fi
for h in haproxy rgw1 rgw2 rgw3; do
  [ -f $h.crt ] && continue
  openssl ecparam -name prime256v1 -genkey -noout -out $h.key
  openssl req -new -key $h.key -subj "/CN=$h" -out $h.csr
  printf 'subjectAltName=DNS:%s\nbasicConstraints=CA:FALSE\nkeyUsage=critical,digitalSignature\nextendedKeyUsage=serverAuth\n' $h > $h.ext
  openssl x509 -req -in $h.csr -CA ca.crt -CAkey ca.key -CAcreateserial -sha256 -days "$DAYS" -extfile $h.ext -out $h.crt 2>/dev/null
  rm -f $h.csr $h.ext
done
cat haproxy.crt haproxy.key > haproxy.pem
chmod 644 ./*.key ./*.pem ./*.crt
ls -1 "$OUT"
