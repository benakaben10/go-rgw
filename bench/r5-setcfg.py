"""Dat khoa trong deploy/dev/packgw.yaml:  python3 -I bench/r5-setcfg.py wal.max_pending_bytes=67108864 blob.no_prefetch=true
Khoa thieu thi them vao cuoi muc; gia tri 'del' xoa khoa (ve mac dinh). In 'changed' neu file doi."""
import re, sys
p = 'deploy/dev/packgw.yaml'; s = open(p).read(); o = s
for kv in sys.argv[1:]:
    k, v = kv.split('=', 1); sec, key = k.split('.', 1)
    m = re.search(r'^%s:\n((?:  .*\n|\s*\n|#.*\n)*)' % sec, s, flags=re.M)
    body = m.group(1)
    pat = re.compile(r'^  %s:[^\n]*\n' % re.escape(key), re.M)
    if v == 'del':
        nb = pat.sub('', body)
    elif pat.search(body):
        nb = pat.sub('  %s: %s\n' % (key, v), body)
    else:
        nb = body.rstrip('\n') + '\n  %s: %s\n' % (key, v)
    s = s[:m.start(1)] + nb + s[m.end(1):]
open(p, 'w').write(s)
print('changed' if s != o else 'same')
