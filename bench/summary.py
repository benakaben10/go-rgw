import json, sys
for l in open(sys.argv[1]):
    r = json.loads(l)
    print("{:7} {:3} ok={:6} err={:4} {:7.1f} op/s {:6.1f} MB/s p50={:7.1f} p90={:7.1f} p99={:7.1f} p999={:7.1f} {}".format(
        r["label"], r["mode"], r["ok"], r["errors"], r["ops_per_s"], r["mb_per_s"], r["p50_ms"], r["p90_ms"], r["p99_ms"], r["p999_ms"], r.get("first_error", "")[:80]))
