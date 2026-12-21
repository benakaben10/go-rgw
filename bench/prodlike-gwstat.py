"""Delta bo dem cua cac instance packgw cho mot lan do cua bench/run-prodlike-objects.sh. In mot dong JSON.
python3 bench/prodlike-gwstat.py RAW TAG
RAW/TAG.gw.pre|post: moi instance mot khoi "C <ten>", "VmRSS/VmHWM <kB>", cac dong metric Prometheus
(packgw_requests_total, packgw_rados_op_seconds_count). RAW/TAG.rss: "<epoch> <rss kB instance 1> ..." moi 2 s."""
import collections, re, sys
RAW, tag = sys.argv[1], sys.argv[2]
def load(path):
    req, ops, hwm, n = collections.Counter(), collections.Counter(), [], 0
    for l in open(path):
        f = l.split()
        if not f: continue
        if f[0] == 'C': n += 1
        elif f[0] == 'VmHWM:': hwm.append(int(f[1]))
        elif f[0].startswith('packgw_requests_total{'):
            d = dict(re.findall(r'(\w+)="([^"]*)"', f[0])); req[f"{d.get('op')}:{d.get('code')}"] += float(f[1])
        elif f[0].startswith('packgw_rados_op_seconds_count{'):
            d = dict(re.findall(r'(\w+)="([^"]*)"', f[0])); ops[f"{d.get('op')}:{d.get('result')}"] += float(f[1])
    return req, ops, hwm, n
a, b = load(f'{RAW}/{tag}.gw.pre'), load(f'{RAW}/{tag}.gw.post')
r = dict(tag=tag, instances=b[3])
r['requests'] = {k: int(v - a[0].get(k, 0)) for k, v in sorted(b[0].items()) if v - a[0].get(k, 0)}
r['rados_ops'] = {k: int(v - a[1].get(k, 0)) for k, v in sorted(b[1].items()) if v - a[1].get(k, 0) and not k.startswith('ping')}
r['put_503'] = sum(v for k, v in r['requests'].items() if k == 'put:503')
rss = []
try:
    for l in open(f'{RAW}/{tag}.rss'):
        f = [int(x) for x in l.split()[1:]]
        if f: rss.append(f)
except FileNotFoundError: pass
M = 1024.0
if rss:
    r['rss_samples'] = len(rss)
    r['rss_max_one_mib'] = round(max(max(x) for x in rss) / M, 1)      # instance lon nhat, mau lon nhat
    r['rss_max_sum_mib'] = round(max(sum(x) for x in rss) / M, 1)      # tong cac instance
    r['rss_avg_sum_mib'] = round(sum(sum(x) for x in rss) / len(rss) / M, 1)
r['hwm_mib'] = [round(x / M, 1) for x in b[2]]                         # dinh RSS tu luc tien trinh khoi dong (VmHWM)
import json; print(json.dumps(r))
