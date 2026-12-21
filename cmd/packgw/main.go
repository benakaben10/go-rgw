// Lenh packgw chay gateway S3 toi gian cho cac bucket source.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"

	"packgw/internal/auth"
	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/expiry"
	"packgw/internal/packstore"
	"packgw/internal/radosx"
	"packgw/internal/s3api"
)

func main() {
	cfgPath := flag.String("config", "/etc/packgw/packgw.yaml", "duong dan file cau hinh")
	debug := flag.Bool("debug", false, "log muc debug")
	flag.Parse()
	lvl := slog.LevelInfo
	if *debug {
		lvl = slog.LevelDebug
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: lvl}))
	if err := run(*cfgPath, log); err != nil {
		log.Error("dung gateway", "err", err)
		os.Exit(1)
	}
}

func run(cfgPath string, log *slog.Logger) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	log = log.With("instance", cfg.InstanceID)
	reg := prometheus.NewRegistry()
	reg.MustRegister(collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))

	// Ket noi RADOS: health check chi tra 200 khi gateway con noi duoc cum.
	var health func(context.Context) error
	var conn *radosx.Conn
	if cfg.Rados.ConfFile != "" {
		conn, err = radosx.Connect(radosx.Config{
			ConfFile: cfg.Rados.ConfFile, User: cfg.Rados.User, Keyring: cfg.Rados.Keyring,
			MaxOps: cfg.Rados.MaxOps, OpTimeout: cfg.Rados.OpTimeout, RWContexts: cfg.Rados.RWContexts, InflightOpBytes: cfg.Rados.InflightOpBytes,
		}, reg)
		if err != nil {
			return err
		}
		defer conn.Close()
		health = conn.Ping
	}

	buckets := config.NewBuckets(cfg.Buckets)
	buckets.SetSSDPrereq(cfg.SSDPrereq())
	stop := make(chan struct{})
	instance := blob.SanitizeInstance(cfg.InstanceID)
	fail := failpoint(log)

	var backend s3api.Backend
	switch cfg.Backend {
	case "memory":
		log.Warn("backend memory: du lieu chi nam trong bo nho, CHI dung cho dev/kiem thu")
		backend = s3api.NewMemBackend()
	case "rados":
		if conn == nil {
			return errors.New("backend rados can rados.conf_file")
		}
		idx, err := conn.OpenPool(cfg.Rados.IndexPool, cfg.Rados.RWContexts)
		if err != nil {
			return fmt.Errorf("mo pool index %s: %w", cfg.Rados.IndexPool, err)
		}
		data := &packstore.Pools{Conn: conn, BalanceReads: cfg.Rados.BalanceReads == nil || *cfg.Rados.BalanceReads}
		st := &packstore.Store{Index: idx, Data: data, Instance: instance, Fail: fail, DedupePeek: cfg.Blob.DedupePeek}
		st.Blobs = &blob.Manager{Instance: instance, Seqs: st, Hook: fail, Params: blob.Params{
			BatchWait: cfg.Blob.BatchWait, BatchBytes: cfg.Blob.BatchBytes, MaxBlob: cfg.Blob.MaxBlob, Lanes: cfg.Blob.Lanes,
			LanePolicy: cfg.Blob.LanePolicy, PackSpillBytes: cfg.Blob.PackSpillBytes, ReplicaAlign: cfg.Blob.ReplicaAlign, InstanceUnique: cfg.InstanceAuto,
			WAL: blob.WALParams{FlushBytes: cfg.WAL.FlushBytes, FlushMax: cfg.WAL.FlushMaxBytes, FlushParallel: cfg.WAL.FlushParallel, ReleaseSmooth: cfg.WAL.ReleaseSmooth, FlushInterval: cfg.WAL.FlushInterval, MaxPending: cfg.WAL.MaxPendingBytes,
				PendingWait: cfg.WAL.PendingWait, LockTTL: cfg.WAL.LockTTL, CloseTimeout: 25 * time.Second},
		}}
		st.Blobs.Stats().Register(reg)
		st.Blobs.BucketMaxBlob = map[string]uint64{}
		for _, b := range cfg.Buckets {
			if b.MaxBlobMiB > 0 {
				st.Blobs.BucketMaxBlob[b.Name] = uint64(b.MaxBlobMiB) << 20
			}
		}
		backend = st
		var walPool *radosx.Pool
		if cfg.WAL.Pool != "" {
			walPool, err = conn.OpenPool(cfg.WAL.Pool, 1)
			if err != nil {
				return fmt.Errorf("mo pool WAL %s: %w", cfg.WAL.Pool, err)
			}
			st.WAL = walPool
		}
		defer st.Blobs.Close() // chay truoc conn.Close (defer theo thu tu nguoc)
		if walPool != nil {
			rctx, rcancel := context.WithCancel(context.Background())
			recDone := make(chan struct{})
			rec := &packstore.Recoverer{WAL: walPool, Buckets: buckets, Instance: instance, Interval: cfg.WAL.RecoverInterval,
				LockTTL: cfg.WAL.LockTTL, Stats: st.Blobs.Stats(), Log: log.With("job", "wal-recover"),
				Pool: func(ctx context.Context, name string) (blob.BlobStore, error) {
					p, _, err := data.Get(ctx, name)
					return p, err
				}}
			go func() { defer close(recDone); rec.Run(rctx) }()
			defer func() { rcancel(); <-recDone }() // dung truoc Blobs.Close
		}
		if cfg.Expiry.Enabled {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() { <-stop; cancel() }()
			job := &expiry.Job{Index: idx, Data: data, Buckets: buckets, Instance: instance, Log: log.With("job", "expiry"),
				Interval: cfg.Expiry.Interval, LockTTL: cfg.Expiry.LockTTL, DeleteConcurrency: cfg.Expiry.DeleteConcurrency, Fail: fail}
			if walPool != nil {
				job.WAL = walPool
			}
			go job.Run(ctx)
		}
	default:
		return fmt.Errorf("backend %q khong ho tro", cfg.Backend)
	}

	rgwAdmin, err := auth.NewRGWAdmin(cfg.RGW.Endpoint, cfg.RGW.AdminAccessKey, cfg.RGW.AdminSecretKey(), cfg.RGW.Timeout)
	if err != nil {
		return err
	}
	rgwURL, err := url.Parse(cfg.RGW.Endpoint)
	if err != nil {
		return err
	}
	// Chuyen tiep nguyen ven: giu Host va duong dan vi ca hai nam trong chuoi ky.
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			pr.SetURL(rgwURL)
			pr.Out.URL.Path, pr.Out.URL.RawPath = pr.In.URL.Path, pr.In.URL.RawPath
			pr.Out.Host = pr.In.Host
		},
		ErrorLog: slog.NewLogLogger(log.Handler(), slog.LevelError),
	}

	go buckets.Watch(cfgPath, 5*time.Second, log, stop)

	srv := &s3api.Server{
		Buckets:          buckets,
		Verifier:         &auth.Verifier{Creds: auth.NewCachedCredentials(rgwAdmin, cfg.RGW.CacheTTL, cfg.RGW.NegativeTTL), Skew: cfg.ClockSkew},
		Owners:           auth.NewCachedOwners(rgwAdmin, cfg.RGW.CacheTTL, cfg.RGW.NegativeTTL),
		Backend:          backend,
		RGW:              proxy,
		MaxObjectSize:    cfg.Limits.MaxObjectSize,
		MaxInflightBytes: cfg.Limits.MaxInflightBytes,
		Health:           health,
		Log:              log,
		Registry:         reg,
	}
	srv.Init(cfg.Limits.MaxInflightPuts)

	hs := &http.Server{
		Addr: cfg.Listen, Handler: srv,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 2 * time.Minute, WriteTimeout: 2 * time.Minute, IdleTimeout: 2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("gateway san sang", "listen", cfg.Listen, "backend", cfg.Backend, "buckets", len(cfg.Buckets))

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	select {
	case err := <-errc:
		return err
	case s := <-sig:
		log.Info("nhan tin hieu, dung dan", "signal", s.String())
	}
	close(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return hs.Shutdown(ctx)
}

// failpoint: bien PACKGW_FAILPOINT=<diem> lam tien trinh tu chet (SIGKILL) dung tai diem do,
// dung de thu kill o moi buoc cua PUT va cua job het han (G3/M3). Khong dat thi khong lam gi.
func failpoint(log *slog.Logger) func(string) {
	want := os.Getenv("PACKGW_FAILPOINT")
	if want == "" {
		return nil
	}
	after, _ := strconv.Atoi(os.Getenv("PACKGW_FAILPOINT_AFTER")) // chet o lan cham thu N (mac dinh 1)
	var hits atomic.Int64
	log.Warn("failpoint dang bat", "diem", want, "lan", max(after, 1))
	return func(p string) {
		if p == want && hits.Add(1) >= int64(after) {
			log.Error("failpoint: tu kill", "diem", p)
			syscall.Kill(os.Getpid(), syscall.SIGKILL)
		}
	}
}
