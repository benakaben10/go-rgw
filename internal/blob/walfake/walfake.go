// Package walfake la pool RADOS gia trong bo nho cho test ack: ssd: object, ghi theo offset, khoa
// co thoi han va cac diem tiem loi. Chi dung trong test.
package walfake

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"packgw/internal/radosx"
)

// Write la mot lan ghi da xay ra (de kiem offset va do dai).
type Write struct {
	Oid string
	Off uint64
	Len int
}

type lock struct {
	cookie string
	exp    time.Time
}

// Pool la mot pool gia.
type Pool struct {
	mu     sync.Mutex
	objs   map[string][]byte
	locks  map[string]lock
	writes []Write
	ops    map[string]int

	// FailWrite (neu khac nil) duoc goi truoc moi WriteAt; tra loi thi lan ghi that bai va khong ghi gi.
	FailWrite func(oid string, off uint64, n int) error
	// Block (neu khac nil): WriteAt cho toi khi dong kenh hoac ctx het han.
	Block chan struct{}
	// DeadCookies: LockExclusive/Unlock cua cookie nay bi loi mang (mo phong gateway bi treo/cach ly).
	DeadCookies map[string]bool
}

// New tao pool gia rong.
func New() *Pool {
	return &Pool{objs: map[string][]byte{}, locks: map[string]lock{}, ops: map[string]int{}, DeadCookies: map[string]bool{}}
}

func (p *Pool) count(op string) { p.ops[op]++ }

// Ops tra so lan goi cua mot thao tac ("write_at", "read", "append", "lock", "remove", ...).
func (p *Pool) Ops(op string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ops[op]
}

// TotalOps tra tong so thao tac da goi.
func (p *Pool) TotalOps() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, v := range p.ops {
		n += v
	}
	return n
}

// Writes tra ban sao nhat ky cac lan WriteAt thanh cong (theo thu tu).
func (p *Pool) Writes() []Write {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]Write(nil), p.writes...)
}

// Bytes tra ban sao noi dung object (nil, false neu khong co).
func (p *Pool) Bytes(oid string) ([]byte, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b, ok := p.objs[oid]
	return append([]byte(nil), b...), ok
}

// Put dat noi dung object truc tiep (khong qua nhat ky).
func (p *Pool) Put(oid string, b []byte) {
	p.mu.Lock()
	p.objs[oid] = append([]byte(nil), b...)
	p.mu.Unlock()
}

// SetBlock dat/bo kenh chan WriteAt.
func (p *Pool) SetBlock(ch chan struct{}) {
	p.mu.Lock()
	p.Block = ch
	p.mu.Unlock()
}

// SetFail dat/bo ham tiem loi.
func (p *Pool) SetFail(f func(oid string, off uint64, n int) error) {
	p.mu.Lock()
	p.FailWrite = f
	p.mu.Unlock()
}

// Kill mo phong cookie khong con noi duoc cum (khong gia han duoc khoa).
func (p *Pool) Kill(cookie string, dead bool) {
	p.mu.Lock()
	p.DeadCookies[cookie] = dead
	p.mu.Unlock()
}

func (p *Pool) WriteAt(ctx context.Context, oid string, data []byte, off uint64) error {
	p.mu.Lock()
	p.count("write_at")
	blk, fail := p.Block, p.FailWrite
	p.mu.Unlock()
	if blk != nil {
		select {
		case <-blk:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if fail != nil {
		if err := fail(oid, off, len(data)); err != nil {
			return err
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	cur := p.objs[oid]
	if end := off + uint64(len(data)); uint64(len(cur)) < end {
		cur = append(cur, make([]byte, end-uint64(len(cur)))...)
	}
	copy(cur[off:], data)
	p.objs[oid] = cur
	p.writes = append(p.writes, Write{oid, off, len(data)})
	return nil
}

func (p *Pool) Append(_ context.Context, oid string, data []byte) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("append")
	p.objs[oid] = append(p.objs[oid], data...)
	return nil
}

func (p *Pool) Read(_ context.Context, oid string, buf []byte, off uint64) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("read")
	b, ok := p.objs[oid]
	if !ok {
		return 0, radosx.ErrNotFound
	}
	if off >= uint64(len(b)) {
		return 0, nil
	}
	return copy(buf, b[off:]), nil
}

func (p *Pool) Stat(_ context.Context, oid string) (uint64, time.Time, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("stat")
	b, ok := p.objs[oid]
	if !ok {
		return 0, time.Time{}, radosx.ErrNotFound
	}
	return uint64(len(b)), time.Now(), nil
}

func (p *Pool) Exists(ctx context.Context, oid string) (bool, error) {
	_, _, err := p.Stat(ctx, oid)
	if errors.Is(err, radosx.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func (p *Pool) Remove(_ context.Context, oid string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("remove")
	if _, ok := p.objs[oid]; !ok {
		return radosx.ErrNotFound
	}
	delete(p.objs, oid)
	delete(p.locks, oid)
	return nil
}

// LockExclusive nhu radosx: lay hoac gia han (cung cookie); khoa con han cua cookie khac -> ErrBusy.
// Tren object chua co thi tao object rong.
func (p *Pool) LockExclusive(_ context.Context, oid, _, cookie, _ string, d time.Duration) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("lock")
	if p.DeadCookies[cookie] {
		return errors.New("walfake: mat ket noi")
	}
	if l, ok := p.locks[oid]; ok && l.cookie != cookie && time.Now().Before(l.exp) {
		return radosx.ErrBusy
	}
	if _, ok := p.objs[oid]; !ok {
		p.objs[oid] = nil
	}
	p.locks[oid] = lock{cookie, time.Now().Add(d)}
	return nil
}

func (p *Pool) Unlock(_ context.Context, oid, _, cookie string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.count("unlock")
	if p.DeadCookies[cookie] {
		return errors.New("walfake: mat ket noi")
	}
	if l, ok := p.locks[oid]; ok && l.cookie == cookie {
		delete(p.locks, oid)
	}
	return nil
}

func (p *Pool) ListPrefix(prefix string) ([]string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for k := range p.objs {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	return out, nil
}
