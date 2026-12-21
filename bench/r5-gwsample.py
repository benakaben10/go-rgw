"""Lay mau metric gateway moi 200 ms: python3 -I gwsample.py OUT SECONDS ip1 ip2 ip3"""
import sys, time, urllib.request, json
out, dur, ips = sys.argv[1], float(sys.argv[2]), sys.argv[3:]
keys = ('packgw_wal_pending_bytes','packgw_wal_gate_used_bytes','packgw_wal_gate_waiters','packgw_wal_oldest_pending_seconds',
        'packgw_wal_flush_bytes_total','packgw_wal_flush_count_total','packgw_wal_backpressure_total')
f = open(out, 'w'); t_end = time.time() + dur
while time.time() < t_end:
    t = time.time(); row = {'t': round(t, 3)}
    for i, ip in enumerate(ips):
        try:
            txt = urllib.request.urlopen(f'http://{ip}:8080/_packgw/metrics', timeout=2).read().decode()
        except Exception: continue
        d = {}
        for l in txt.splitlines():
            if l.startswith(('packgw_get_','packgw_wal_flush_active','packgw_wal_gate_wait_ms_','packgw_wal_flush_write_ms_','packgw_wal_flush_write_kib_','packgw_blob_lane_wait_ms_','packgw_wal_write_ms_')) or l.startswith(keys):
                a, b = l.rsplit(' ', 1); d[a] = float(b)
        row[i] = d
    f.write(json.dumps(row) + '\n'); f.flush()
    time.sleep(max(0, 0.2 - (time.time() - t)))
