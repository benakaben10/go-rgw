#!/bin/bash
# Mot RGW tu phuc vu TLS tren cong 443 (khong qua HAProxy), chay trong container rieng (rgw1..3 cua compose.yaml).
# Cung cum, cung zone/pool voi RGW cua container ceph. Cau hinh: lay ceph.conf da xuat (/etc/ceph, chi doc), chep
# nguyen muc [client.rgw.gw] thanh [client.rgw.<ten>] va chi doi rgw_frontends, nen moi thong so kieu prod giong RGW san co
# ([client] rgw_* dung chung). Keyring client.rgw.<ten> do dev/cluster/start.sh tao va xuat.
# TLS: chung chi ECDSA P-256 tu dev/tls/gen.sh (mount vao /tls), chi TLS 1.3.
set -euo pipefail
NAME=${RGW_NAME:-$(hostname)}
SRC=/etc/ceph/ceph.conf; KEYRING=/etc/ceph/ceph.client.rgw.$NAME.keyring; CONF=/run/ceph-$NAME.conf
for f in $SRC $KEYRING /tls/$NAME.crt /tls/$NAME.key; do
  for _ in $(seq 1 60); do [ -s $f ] && break; sleep 1; done
  [ -s $f ] || { echo "[rgw-tls] thieu $f (chay dev/tls/gen.sh; keyring do container ceph xuat)"; exit 1; }
done
FRONT="beast ssl_port=443 ssl_certificate=/tls/$NAME.crt ssl_private_key=/tls/$NAME.key ssl_options=no_sslv2:no_sslv3:no_tlsv1:no_tlsv1_1:no_tlsv1_2"
{
  cat $SRC
  echo "[client.rgw.$NAME]"
  sed -n '/^\[client\.rgw\.gw\]/,/^\[/p' $SRC | grep -vE '^\[|^rgw_frontends'
  echo "rgw_frontends = $FRONT"
} > $CONF
mkdir -p /var/run/ceph /var/log/ceph
echo "[rgw-tls] $NAME: $(sed -n "/^\[client\.rgw\.$NAME\]/,\$p" $CONF | tr '\n' ';')"
exec radosgw -f -c $CONF -n client.rgw.$NAME --keyring $KEYRING
