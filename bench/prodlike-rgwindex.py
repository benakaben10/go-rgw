"""Chay trong container ceph: python3 - <bucket> < bench/prodlike-rgwindex.py
Dem object RADOS du lieu va omap index (so entry, byte khoa + gia tri) cua mot bucket RGW, quy ra moi 1 trieu object."""
import json, subprocess, sys, rados
b = sys.argv[1]
st = json.loads(subprocess.check_output(['radosgw-admin', 'bucket', 'stats', '--bucket', b]))
marker, bid = st['marker'], st['id']
nobj = st['usage'].get('rgw.main', {}).get('num_objects', 0)
pools = json.loads(subprocess.check_output(['radosgw-admin', 'zone', 'get']))['placement_pools']
pr = st.get('placement_rule', '') or 'default-placement'
pp = next(p['val'] for p in pools if p['key'] == pr.split('/')[0] or (pr == 'rep3' and p['key'] == 'rep3'))
dpool = pp['storage_classes']['STANDARD']['data_pool']; ipool = pp['index_pool']
c = rados.Rados(conffile='/etc/ceph/ceph.conf'); c.connect()
di = c.open_ioctx(dpool); ii = c.open_ioctx(ipool)
ndata = sum(1 for o in di.list_objects() if o.key.startswith(marker + '_'))
shards = [o.key for o in ii.list_objects() if o.key.startswith('.dir.' + bid)]
ent = kb = vb = 0
for s in shards:
    start = ''
    while True:
        with rados.ReadOpCtx() as op:
            it, _ = ii.get_omap_vals(op, start, '', 1000)
            ii.operate_read_op(op, s)
            got = list(it)
        for k, v in got:
            ent += 1; kb += len(k); vb += len(v or b'')
        if len(got) < 1000: break
        start = got[-1][0]
per = 1e6 / max(nobj, 1)
print(f"RGW bucket={b} placement={pr} data_pool={dpool} s3_objects={nobj} rados_data_objects={ndata} index_shards={len(shards)} "
      f"omap_entries={ent} omap_bytes={kb+vb} ({(kb+vb)/max(ent,1):.0f} B/entry, khoa {kb/max(ent,1):.0f} B)")
print(f"RESULT rgw-counts bucket={b} per_1M: rados_data_objects={ndata*per:.0f} index_shards={len(shards)} omap_entries={ent*per:.0f} omap_MiB={(kb+vb)*per/2**20:.1f} (mot ban sao, logic)")
