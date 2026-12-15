"""python3 bench/prodlike-maxmbs.py DIR PREFIX: MB/s PUT lon nhat trong cac ket qua rgwbench co ten kich ban bat dau bang PREFIX."""
import glob, json, os, sys
best = 0.0
for f in glob.glob(os.path.join(sys.argv[1], '*.json')):
    d = json.load(open(f))
    if not d.get('scenario', '').startswith(sys.argv[2]): continue
    for p in d['phases']:
        if p['phase'] != 'preload' and 'put' in p['ops']: best = max(best, p['ops']['put']['mb_per_s'])
print(round(best, 2))
