package s3api

import (
	"context"
	"errors"
	"time"

	"packgw/internal/config"
	"packgw/internal/keyparse"
)

// ObjectInfo la thong tin object lay tu entry index, khong can doc blob.
type ObjectInfo struct {
	Size        int64
	MD5         [16]byte
	ModTime     time.Time
	ContentType string
	// Locator la vi tri du lieu do backend tu dinh nghia (blob, offset...).
	Locator any
}

// PutObject la object da doc het vao bo nho va da tinh checksum.
type PutObject struct {
	Body        []byte
	MD5         [16]byte
	CRC32C      uint32
	ContentType string
	ModTime     time.Time
}

// Backend luu va doc object. Dinh dang tren dia (blob, index, manifest) thuoc ve backend.
type Backend interface {
	// Put ghi object. Key da ton tai: cung md5 thi thanh cong, khac thi ErrPreconditionFailed.
	Put(ctx context.Context, b *config.Bucket, k keyparse.Key, obj PutObject) error
	// Stat tra thong tin object; object khong co hoac da qua han luu thi ErrNoSuchKey.
	Stat(ctx context.Context, b *config.Bucket, k keyparse.Key) (ObjectInfo, error)
	// ReadRange doc [off, off+n). Doc toan bo object thi backend doi chieu crc32c.
	ReadRange(ctx context.Context, b *config.Bucket, info ObjectInfo, off, n int64) ([]byte, error)
}

var (
	ErrNoSuchKey          = errors.New("s3api: object khong ton tai")
	ErrPreconditionFailed = errors.New("s3api: key da ton tai voi noi dung khac")
	ErrBusy               = errors.New("s3api: backend qua tai")
	ErrInvalidKeyDate     = errors.New("s3api: ngay trong key khong hop le")
)
