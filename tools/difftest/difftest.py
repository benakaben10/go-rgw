"""Kiem thu vi sai lop xac thuc (moc G4): cung mot request, ky bang botocore (client doc lap,
co ca SigV2 va SigV4), gui toi RGW va toi gateway; ket qua chap nhan/tu choi phai trung nhau."""
import base64, contextlib, datetime, email.utils, hashlib, os, sys, time, uuid
import botocore.auth as ba
from botocore.auth import S3SigV4Auth, S3SigV4QueryAuth, HmacV1Auth, HmacV1QueryAuth
from botocore.awsrequest import AWSRequest
from botocore.credentials import Credentials
from botocore.httpsession import URLLib3Session

TARGETS = {"rgw": os.environ.get("RGW", "http://ceph:8000"), "gw": os.environ.get("GW", "http://go-rgw-packgw-1:8080")}
OWNER = Credentials("DEVCAMOWNER000000001", "devcamownersecret00000000000000000000001")
OTHER = Credentials("DEVOTHERUSER00000001", "devotherusersecret0000000000000000000001")
WRONG = Credentials("DEVCAMOWNER000000001", "wrong-secret")
NOKEY = Credentials("NOSUCHKEY00000000001", "whatever")
REGION, BUCKET = "default", "obj-45d"
RUN = uuid.uuid4().hex[:8]
http = URLLib3Session()

class UnsignedV4(S3SigV4Auth):
    def _should_sha256_sign_payload(self, request):
        return False

@contextlib.contextmanager
def clock(offset):
    """Lam botocore ky voi dong ho lech offset giay."""
    real_dt, real_fd = ba.get_current_datetime, ba.formatdate
    ba.get_current_datetime = lambda: real_dt() + datetime.timedelta(seconds=offset)
    ba.formatdate = lambda *a, **k: email.utils.formatdate(time.time() + offset, usegmt=True)
    try:
        yield
    finally:
        ba.get_current_datetime, ba.formatdate = real_dt, real_fd

def url(base, key, query=""):
    from urllib.parse import quote
    return f"{base}/{BUCKET}/{quote(key, safe='/~')}" + (f"?{query}" if query else "")

def send(method, u, signer=None, body=b"", headers=None, presign=None, tamper=None):
    req = AWSRequest(method=method, url=u, data=body, headers=dict(headers or {}))
    if signer:
        signer.add_auth(req)
    p = req.prepare()
    if tamper:
        p = tamper(p)
    r = http.send(p)
    code = ""
    if r.status_code >= 300 and r.content:
        import re
        m = re.search(rb"<Code>([^<]+)</Code>", r.content)
        code = m.group(1).decode() if m else ""
    return r.status_code, code

def presigned(method, u, signer):
    req = AWSRequest(method=method, url=u)
    signer.add_auth(req)
    return req.prepare().url

def case_list(base):
    k = f"C01/20261212103045/diff-{RUN}.jpg"
    ks = f"C01/20261212103045/diff {RUN} a+b=c(1)~é.jpg"
    body = b"source-frame-" + RUN.encode()
    md5 = base64.b64encode(hashlib.md5(body).digest()).decode()
    v4 = lambda c=OWNER, r=REGION: S3SigV4Auth(c, "s3", r)
    tamper_sig = lambda p: (setattr(p, "url", p.url.replace("Signature=", "Signature=0")) or p)
    return [
        ("PUT v4 header", lambda: send("PUT", url(base, k), v4(), body, {"Content-Type": "image/jpeg"})),
        ("PUT v4 key ky tu dac biet", lambda: send("PUT", url(base, ks), v4(), body)),
        ("PUT v4 unsigned payload", lambda: send("PUT", url(base, k + ".u"), UnsignedV4(OWNER, "s3", REGION), body)),
        ("PUT v4 sai hash payload", lambda: send("PUT", url(base, k + ".h"), v4(), body, tamper=lambda p: (p.headers.__setitem__("X-Amz-Content-SHA256", hashlib.sha256(b"x").hexdigest()), p)[1])),
        ("PUT v2 header + Content-MD5", lambda: send("PUT", url(base, k + ".v2"), HmacV1Auth(OWNER), body, {"Content-MD5": md5, "Content-Type": "image/jpeg"})),
        ("PUT v2 sai Content-MD5", lambda: send("PUT", url(base, k + ".v2b"), HmacV1Auth(OWNER), body, {"Content-MD5": base64.b64encode(b"0" * 16).decode()})),
        ("GET v4 header", lambda: send("GET", url(base, k), v4())),
        ("GET v4 key ky tu dac biet", lambda: send("GET", url(base, ks), v4())),
        ("HEAD v4 header", lambda: send("HEAD", url(base, k), v4())),
        ("GET v4 Range", lambda: send("GET", url(base, k), v4(), headers={"Range": "bytes=2-5"})),
        ("GET v4 khong ton tai", lambda: send("GET", url(base, k + ".none"), v4())),
        ("GET v4 sai secret", lambda: send("GET", url(base, k), v4(WRONG))),
        ("GET v4 key khong ton tai", lambda: send("GET", url(base, k), v4(NOKEY))),
        ("GET v4 khong phai chu bucket", lambda: send("GET", url(base, k), v4(OTHER))),
        ("GET v4 lech dong ho -20 phut", lambda: (lambda: clock(-1200))() and None or _with(clock(-1200), lambda: send("GET", url(base, k), v4()))),
        ("GET v4 lech dong ho -10 phut", lambda: _with(clock(-600), lambda: send("GET", url(base, k), v4()))),
        ("GET v4 region khac trong scope", lambda: send("GET", url(base, k), v4(r="us-east-1"))),
        ("GET v4 presigned", lambda: send("GET", presigned("GET", url(base, k), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=3600)))),
        ("GET v4 presigned key dac biet", lambda: send("GET", presigned("GET", url(base, ks), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=3600)))),
        ("GET v4 presigned het han", lambda: _with(clock(-7200), lambda: send("GET", presigned("GET", url(base, k), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=3600))))),
        ("GET v4 presigned sua chu ky", lambda: send("GET", presigned("GET", url(base, k), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=3600)).replace("X-Amz-Signature=", "X-Amz-Signature=0"))),
        ("GET v4 presigned qua 7 ngay", lambda: send("GET", presigned("GET", url(base, k), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=8 * 86400)))),
        ("GET v4 presigned + response-content-type", lambda: send("GET", presigned("GET", url(base, k, "response-content-type=text%2Fplain"), S3SigV4QueryAuth(OWNER, "s3", REGION, expires=600)))),
        ("GET v2 header", lambda: send("GET", url(base, k), HmacV1Auth(OWNER))),
        ("GET v2 header key dac biet", lambda: send("GET", url(base, ks), HmacV1Auth(OWNER))),
        ("GET v2 sai secret", lambda: send("GET", url(base, k), HmacV1Auth(WRONG))),
        ("GET v2 lech dong ho -20 phut", lambda: _with(clock(-1200), lambda: send("GET", url(base, k), HmacV1Auth(OWNER)))),
        ("GET v2 khong phai chu bucket", lambda: send("GET", url(base, k), HmacV1Auth(OTHER))),
        ("GET v2 presigned", lambda: send("GET", presigned("GET", url(base, k), HmacV1QueryAuth(OWNER, expires=3600)))),
        ("GET v2 presigned key dac biet", lambda: send("GET", presigned("GET", url(base, ks), HmacV1QueryAuth(OWNER, expires=3600)))),
        ("GET v2 presigned het han", lambda: send("GET", presigned("GET", url(base, k), HmacV1QueryAuth(OWNER, expires=-60)))),
        ("GET v2 presigned sua chu ky", lambda: send("GET", presigned("GET", url(base, k), HmacV1QueryAuth(OWNER, expires=3600)), tamper=tamper_sig)),
        ("GET v2 presigned + response-content-type", lambda: send("GET", presigned("GET", url(base, k, "response-content-type=text%2Fplain"), HmacV1QueryAuth(OWNER, expires=600)))),
        ("GET an danh", lambda: send("GET", url(base, k))),
        ("PUT ghi de cung noi dung", lambda: send("PUT", url(base, k), v4(), body)),
    ]

def _with(cm, fn):
    with cm:
        return fn()

def main():
    results = {}
    for t, base in TARGETS.items():
        results[t] = [(name, fn()) for name, fn in case_list(base)]
    mismatch = 0
    print(f"{'truong hop':44} {'RGW':28} {'gateway':28}")
    for (name, a), (_, b) in zip(results["rgw"], results["gw"]):
        same_class = (a[0] < 300) == (b[0] < 300) and (a[0] < 300 or a[1] == b[1])
        mark = "  " if same_class and a[0] == b[0] else ("~ " if same_class else "XX")
        if mark == "XX":
            mismatch += 1
        print(f"{mark}{name:42} {str(a[0]) + ' ' + a[1]:28} {str(b[0]) + ' ' + b[1]:28}")
    print(f"\nkhac nhau ve chap nhan/tu choi hoac ma loi: {mismatch}")
    sys.exit(1 if mismatch else 0)

main()
