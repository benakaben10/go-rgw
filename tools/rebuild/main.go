// rebuild dung lai object index cua mot (bucket, ngay) bang cach quet blob. Chi them entry
// con thieu, khong ghi de entry dang co.
//
// Gioi han: neu cung mot key co hai ban ghi khac md5 trong blob (mot PUT da nhan 412 nhung
// du lieu van nam trong blob), cong cu chon ban ghi co mtime som nhat va bao xung dot.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"packgw/internal/blob"
	"packgw/internal/config"
	"packgw/internal/index"
	"packgw/internal/radosx"
)

var verbose, allowWAL bool

type cand struct {
	e        index.Entry
	conflict bool
}

func main() {
	cfgPath := flag.String("config", "/etc/packgw/packgw.yaml", "file cau hinh gateway")
	bucket := flag.String("bucket", "", "bucket")
	day := flag.String("day", "", "ngay yyyymmdd")
	dry := flag.Bool("dry-run", false, "chi bao cao, khong ghi")
	flag.BoolVar(&verbose, "v", false, "in vai entry duoc them")
	flag.BoolVar(&allowWAL, "allow-unflushed-wal", false, "van chay du con object wal.* cua bucket (du lieu chua flush se khong duoc quet)")
	flag.Parse()
	if err := run(*cfgPath, *bucket, *day, *dry); err != nil {
		fmt.Fprintln(os.Stderr, "rebuild:", err)
		os.Exit(1)
	}
}

func run(cfgPath, bucketName, day string, dry bool) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	var b *config.Bucket
	for i := range cfg.Buckets {
		if cfg.Buckets[i].Name == bucketName {
			b = &cfg.Buckets[i]
		}
	}
	if b == nil {
		return fmt.Errorf("bucket %q khong co trong cau hinh", bucketName)
	}
	dayT, err := time.ParseInLocation("20060102", day, time.UTC)
	if err != nil {
		return err
	}
	ctx := context.Background()
	conn, err := radosx.Connect(radosx.Config{ConfFile: cfg.Rados.ConfFile, User: cfg.Rados.User, Keyring: cfg.Rados.Keyring, OpTimeout: cfg.Rados.OpTimeout}, nil)
	if err != nil {
		return err
	}
	defer conn.Close()
	ip, err := conn.OpenPool(cfg.Rados.IndexPool, 1)
	if err != nil {
		return err
	}
	dp, err := conn.OpenPool(b.DataPool, 1)
	if err != nil {
		return err
	}
	// Bucket ack: ssd: du lieu da ack nhung chua flush con nam trong WAL, blob HDD chua day du. Phai
	// khoi phuc WAL (goi packgw, hoac cho no tu flush) truoc khi quet, neu khong entry se thieu.
	if b.Ack == "ssd" && cfg.WAL.Pool != "" {
		wp, err := conn.OpenPool(cfg.WAL.Pool, 1)
		if err != nil {
			return err
		}
		left, err := wp.ListPrefix(blob.WALPrefix + "blob." + b.Name + ".")
		if err != nil {
			return err
		}
		if len(left) > 0 {
			fmt.Fprintf(os.Stderr, "CANH BAO: con %d object WAL chua flush/khoi phuc cua bucket %s (vd %s); entry cua du lieu trong do se thieu.\n", len(left), b.Name, left[0])
			if !allowWAL {
				return errors.New("khoi phuc WAL truoc (packgw tu lam moi recover_interval) roi chay lai, hoac dung -allow-unflushed-wal")
			}
		}
	}
	req, align, err := dp.Alignment(ctx)
	if err != nil {
		return err
	}
	if !req {
		align = 0
	}
	// Ban ghi cua ngay D nam trong cac cua so ghi tu D-1 toi D+1.
	lo, hi := dayT.Add(-24*time.Hour), dayT.Add(48*time.Hour)
	type win struct {
		w, ins string
		seq    uint32
	}
	var wins []win
	if err := ip.OmapList(ctx, index.ManifestName(b.Name), "", index.WindowPrefix, 100000, func(k string, v []byte) {
		w, ins, ok := index.ParseWindowKey(k)
		ws, _, err := blob.WindowRange(w)
		sv, err2 := index.UnmarshalSeq(v)
		if ok && err == nil && err2 == nil && !ws.Before(lo) && ws.Before(hi) {
			wins = append(wins, win{w, ins, sv.Seq})
		}
	}); err != nil {
		return err
	}
	found := map[string]map[string]*cand{} // object index -> khoa -> ung vien
	var nRec, nBad, nSkip, nBlobs int
	for _, w := range wins {
		for seq := uint32(0); seq <= w.seq; seq++ {
			oid := blob.Name(b.Name, w.w, w.ins, seq)
			size, _, err := dp.Stat(ctx, oid)
			if err != nil {
				continue // blob chua tung duoc ghi hoac da bi xoa
			}
			nBlobs++
			sk, err := blob.Scan(func(off uint64, buf []byte) (int, error) { return dp.Read(ctx, oid, buf, off) }, size, align, true,
				func(r blob.ScannedRecord) error {
					nRec++
					if !r.DataOK {
						nBad++
						return nil
					}
					k, err := b.Pattern.Parse(r.Key)
					if err != nil || k.Day() != day {
						return nil
					}
					e := index.Entry{Window: w.w, Instance: w.ins, Seq: seq, Offset: r.DataOffset, Length: uint32(r.DataLen), CRC32C: r.CRC32C, MD5: r.MD5, MTime: r.MTime}
					io := index.ObjectName(b.Name, day, k.Source)
					if found[io] == nil {
						found[io] = map[string]*cand{}
					}
					c := found[io][k.Suffix()]
					switch {
					case c == nil:
						found[io][k.Suffix()] = &cand{e: e}
					case c.e.MD5 != e.MD5:
						c.conflict = true
						if e.MTime.Before(c.e.MTime) {
							c.e = e
						}
					}
					return nil
				})
			nSkip += sk
			if err != nil {
				return fmt.Errorf("quet %s: %w", oid, err)
			}
		}
	}
	var added, present, conflicts int
	for io, keys := range found {
		source := io[len(index.ObjectName(b.Name, day, "")):]
		existing := map[string]bool{}
		if err := ip.OmapList(ctx, io, "", "", 0, func(k string, _ []byte) { existing[k] = true }); err != nil && !errors.Is(err, radosx.ErrNotFound) {
			return err
		}
		add := map[string][]byte{}
		for k, c := range keys {
			if c.conflict {
				conflicts++
			}
			if existing[k] {
				present++
				continue
			}
			add[k] = c.e.Marshal()
			if verbose && len(add) <= 2 {
				fmt.Printf("  them %s %s (blob %s/%s/%d @%d, mtime %s)\n", io, k, c.e.Window, c.e.Instance, c.e.Seq, c.e.Offset, c.e.MTime.Format(time.RFC3339))
			}
		}
		added += len(add)
		if dry || len(add) == 0 {
			continue
		}
		if err := ip.OmapSet(ctx, index.SourcesName(b.Name, day), map[string][]byte{source: nil}); err != nil {
			return err
		}
		if err := ip.OmapSet(ctx, index.ManifestName(b.Name), map[string][]byte{index.DayKey(day): nil}); err != nil {
			return err
		}
		for len(add) > 0 {
			chunk := map[string][]byte{}
			for k, v := range add {
				chunk[k] = v
				delete(add, k)
				if len(chunk) == 1000 {
					break
				}
			}
			if err := ip.OmapSet(ctx, io, chunk); err != nil {
				return err
			}
		}
	}
	fmt.Printf("bucket=%s ngay=%s cua_so=%d blob=%d ban_ghi=%d crc_sai=%d vung_bo_qua=%d object_index=%d entry_co_san=%d entry_them=%d xung_dot=%d dry_run=%v\n",
		b.Name, day, len(wins), nBlobs, nRec, nBad, nSkip, len(found), present, added, conflicts, dry)
	return nil
}
