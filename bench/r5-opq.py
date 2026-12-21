import sys, re, collections, urllib.request, json
def snap(ips):
    d = collections.Counter()
    for ip in ips:
        for l in urllib.request.urlopen(f'http://{ip}:8080/_packgw/metrics').read().decode().splitlines():
            m = re.match(r'packgw_(rados_op_seconds|http_request_seconds|request_seconds)_bucket\{(.*)\} (\S+)', l)
            if m: d[(m.group(1), m.group(2))] += float(m.group(3))
    return d
if sys.argv[1] == 'snap':
    json.dump({repr(k): v for k, v in snap(sys.argv[3:]).items()}, open(sys.argv[2], 'w'))
else:
    a = {eval(k): v for k, v in json.load(open(sys.argv[2])).items()}; b = {eval(k): v for k, v in json.load(open(sys.argv[3])).items()}
    ops = collections.defaultdict(list)
    for (n, lbl), v in b.items():
        dd = dict(re.findall(r'(\w+)="([^"]*)"', lbl)); le = dd.pop('le')
        ops[(n, tuple(sorted(dd.items())))].append((float('inf') if le == '+Inf' else float(le), v - a.get((n, lbl), 0)))
    for k, bs in sorted(ops.items()):
        bs.sort(); tot = bs[-1][1]
        if tot < 20: continue
        q = lambda p: next(le for le, c in bs if c >= p * tot)
        print(k[0][:12], dict(k[1]), 'n=%d p50=%s p99=%s p99.9=%s' % (tot, q(.5), q(.99), q(.999)))
