package s3api

import (
	"context"
	"fmt"
	"hash/crc32"
	"sync"
	"time"

	"packgw/internal/config"
	"packgw/internal/keyparse"
)

// MemBackend giu object trong bo nho. CHI dung cho dev va kiem thu vi sai cua lop S3/auth:
// mat het du lieu khi khoi dong lai, khong phai dinh dang tren dia.
type MemBackend struct {
	mu  sync.RWMutex
	m   map[string]memObj
	Now func() time.Time
}

type memObj struct {
	info ObjectInfo
	data []byte
	crc  uint32
}

func NewMemBackend() *MemBackend { return &MemBackend{m: map[string]memObj{}, Now: time.Now} }

func memKey(b *config.Bucket, k keyparse.Key) string { return b.Name + "/" + k.Raw }

func (m *MemBackend) Put(_ context.Context, b *config.Bucket, k keyparse.Key, obj PutObject) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if old, ok := m.m[memKey(b, k)]; ok && b.Dedupe == "check" && !m.expired(b, old.info) {
		if old.info.MD5 == obj.MD5 {
			return nil
		}
		return ErrPreconditionFailed
	}
	m.m[memKey(b, k)] = memObj{
		info: ObjectInfo{Size: int64(len(obj.Body)), MD5: obj.MD5, ModTime: obj.ModTime, ContentType: obj.ContentType},
		data: append([]byte(nil), obj.Body...), crc: obj.CRC32C,
	}
	return nil
}

func (m *MemBackend) expired(b *config.Bucket, info ObjectInfo) bool {
	return !m.Now().Before(info.ModTime.Add(b.Retention()))
}

func (m *MemBackend) Stat(_ context.Context, b *config.Bucket, k keyparse.Key) (ObjectInfo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	o, ok := m.m[memKey(b, k)]
	if !ok || m.expired(b, o.info) {
		return ObjectInfo{}, ErrNoSuchKey
	}
	info := o.info
	info.Locator = memKey(b, k)
	return info, nil
}

func (m *MemBackend) ReadRange(_ context.Context, _ *config.Bucket, info ObjectInfo, off, n int64) ([]byte, error) {
	m.mu.RLock()
	o, ok := m.m[info.Locator.(string)]
	m.mu.RUnlock()
	if !ok {
		return nil, ErrNoSuchKey
	}
	if off == 0 && n == int64(len(o.data)) && crc32.Checksum(o.data, crcTable) != o.crc {
		return nil, fmt.Errorf("membackend: sai crc32c")
	}
	return o.data[off : off+n], nil
}
