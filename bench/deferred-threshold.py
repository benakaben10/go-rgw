import json, sys, os, glob
RAW = sys.argv[1]; JL = sys.argv[2]
res = {}
for l in open(JL):
    r = json.loads(l); res[r['label']] = r
def osd(tag, i): return json.load(open(f'{RAW}/{tag}.osd{i}.json'))
def blk(tag):
    d = {}
    for l in open(f'{RAW}/{tag}.blk'):
        f = l.split(); d[f[0]] = [int(x) for x in f[1:]]
    return d
def lat(a, b):  # delta avg from {'avgcount','sum'}
    n = b['avgcount'] - a['avgcount']; return (b['sum'] - a['sum']) / n * 1000 if n else 0.0
tags = sorted({os.path.basename(p).split('.pre')[0] for p in glob.glob(f'{RAW}/*.pre.blk')}, key=lambda t: (t[1], t[3], t[5:]))
rows = []
print("Per-run deltas, HDD OSDs 0-5 summed (pre snapshot before run, post snapshot after 30 s settle)\n")
for t in tags:
    if not os.path.exists(f'{RAW}/{t}.post.blk'): continue
    s = dict(defer_ops=0, defer_bytes=0, wbig=0, wbig_bytes=0, wbig_def=0, wsmall=0, wsmall_bytes=0, wal=0, hdd_b=0, hdd_io=0, db_b=0)
    commit, opw = [], []
    for i in range(6):
        a, b = osd(t + '.pre', i), osd(t + '.post', i)
        A, B = a['bluestore'], b['bluestore']
        d = lambda k: B[k] - A[k]
        s['defer_ops'] += d('submitted_deferred_writes'); s['defer_bytes'] += d('submitted_deferred_write_bytes')
        s['wbig'] += d('write_big'); s['wbig_bytes'] += d('write_big_bytes'); s['wbig_def'] += d('write_big_deferred')
        s['wsmall'] += d('write_small'); s['wsmall_bytes'] += d('write_small_bytes')
        s['wal'] += b['bluefs']['bytes_written_wal'] - a['bluefs']['bytes_written_wal']
        commit.append(lat(A['txc_commit_lat'], B['txc_commit_lat']))
        opw.append(lat(a['osd']['op_w_latency'], b['osd']['op_w_latency']))
    ba, bb = blk(t + '.pre'), blk(t + '.post')
    for i in range(6):
        s['hdd_io'] += bb[f'hdd{i}'][4] - ba[f'hdd{i}'][4]
        s['hdd_b'] += (bb[f'hdd{i}'][6] - ba[f'hdd{i}'][6]) * 512
        s['db_b'] += (bb[f'db{i}'][6] - ba[f'db{i}'][6]) * 512
    # ceph osd perf samples (commit_latency_ms) for osd 0-5
    samp = []
    # sampler lines: "<epoch> <ceph osd perf -f json>"; the JSON may be split over lines, so join and split on the start marker
    txt = ' '.join(l for l in open(f'{RAW}/{t}.osdperf').read().splitlines() if not l.strip().isdigit())
    docs = []
    for chunk in txt.split('{"pg_ready"')[1:]:
        try: docs.append(json.JSONDecoder().raw_decode('{"pg_ready"' + chunk)[0])
        except ValueError: pass  # last sample truncated when the sampler was killed
    for j in docs:
        infos = j.get('osdstats', j).get('osd_perf_infos', [])
        for o in infos:
            if o['id'] < 6 and o['perf_stats']['commit_latency_ms'] > 0: samp.append(o['perf_stats']['commit_latency_ms'])
    r = res.get(t, {})
    row = dict(tag=t, ops=r.get('ops_per_s', 0), p50=r.get('p50_ms', 0), p99=r.get('p99_ms', 0), ok=r.get('ok', 0), err=r.get('errors', 0),
               commit_avg=sum(commit)/6, commit_max=max(commit), opw_avg=sum(opw)/6,
               perf_avg=(sum(samp)/len(samp) if samp else 0), perf_max=(max(samp) if samp else 0), nsamp=len(samp), **s)
    rows.append(row)
    M = 1 << 20
    print(f"{t}: {row['ops']:.1f} op/s p50={row['p50']:.0f}ms p99={row['p99']:.0f}ms ok={row['ok']} err={row['err']}")
    print(f"  deferred(submitted): {s['defer_ops']} ops {s['defer_bytes']/M:.0f} MiB | write_big {s['wbig']} ops {s['wbig_bytes']/M:.0f} MiB (write_big_deferred {s['wbig_def']}) | write_small {s['wsmall']} ops {s['wsmall_bytes']/M:.1f} MiB")
    print(f"  bluefs bytes_written_wal {s['wal']/M:.0f} MiB | block.db device written {s['db_b']/M:.0f} MiB | HDD device written {s['hdd_b']/M:.0f} MiB in {s['hdd_io']} IOs (avg {s['hdd_b']/max(s['hdd_io'],1)/1024:.0f} KiB/IO)")
    print(f"  txc_commit_lat avg over OSDs {row['commit_avg']:.1f} ms (worst OSD {row['commit_max']:.1f}) | op_w_latency avg {row['opw_avg']:.1f} ms | ceph osd perf commit_latency_ms (osd.0-5, non-zero 5 s samples) avg {row['perf_avg']:.1f} max {row['perf_max']} ({len(samp)} samples)\n")
json.dump(rows, open(f'{RAW}/rows.json', 'w'))
