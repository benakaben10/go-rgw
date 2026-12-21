package auth

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"
)

// ttlCache la cache co thoi han, cache ca ket qua "khong ton tai" voi thoi han rieng,
// va gop cac lan tra cuu dong thoi cung khoa thanh mot lan goi nguon.
type ttlCache[V any] struct {
	ttl, negTTL time.Duration
	notFound    error // loi duoc cache nhu ket qua phu dinh
	maxEntries  int
	now         func() time.Time

	mu sync.Mutex
	m  map[string]cacheEntry[V]
	sf singleflight.Group
}

type cacheEntry[V any] struct {
	val     V
	missing bool
	expires time.Time
}

func newTTLCache[V any](ttl, negTTL time.Duration, notFound error, now func() time.Time) *ttlCache[V] {
	if now == nil {
		now = time.Now
	}
	return &ttlCache[V]{ttl: ttl, negTTL: negTTL, notFound: notFound, maxEntries: 100000, now: now, m: map[string]cacheEntry[V]{}}
}

func (c *ttlCache[V]) get(ctx context.Context, key string, load func(context.Context, string) (V, error)) (V, error) {
	var zero V
	c.mu.Lock()
	e, ok := c.m[key]
	c.mu.Unlock()
	if ok && c.now().Before(e.expires) {
		if e.missing {
			return zero, c.notFound
		}
		return e.val, nil
	}
	v, err, _ := c.sf.Do(key, func() (any, error) {
		v, err := load(ctx, key)
		switch {
		case err == nil:
			c.put(key, cacheEntry[V]{val: v, expires: c.now().Add(c.ttl)})
		case errors.Is(err, c.notFound):
			c.put(key, cacheEntry[V]{missing: true, expires: c.now().Add(c.negTTL)})
		}
		return v, err // loi tam thoi khong duoc cache
	})
	if err != nil {
		return zero, err
	}
	return v.(V), nil
}

func (c *ttlCache[V]) put(key string, e cacheEntry[V]) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.m) >= c.maxEntries {
		now := c.now()
		for k, old := range c.m {
			if !now.Before(old.expires) {
				delete(c.m, k)
			}
		}
		for k := range c.m { // van day: bo bot mot nua bat ky
			if len(c.m) < c.maxEntries/2 {
				break
			}
			delete(c.m, k)
		}
	}
	c.m[key] = e
}

// CachedCredentials cache access key (mac dinh 60 giay) va key khong ton tai (10 giay).
// Key bi thu hoi o RGW con hieu luc toi khi cache het han.
type CachedCredentials struct {
	src   CredentialStore
	cache *ttlCache[Credential]
}

func NewCachedCredentials(src CredentialStore, ttl, negTTL time.Duration) *CachedCredentials {
	return &CachedCredentials{src: src, cache: newTTLCache[Credential](ttl, negTTL, ErrNoSuchKey, nil)}
}

func (c *CachedCredentials) LookupKey(ctx context.Context, ak string) (Credential, error) {
	return c.cache.get(ctx, ak, c.src.LookupKey)
}

// CachedOwners cache chu bucket.
type CachedOwners struct {
	src   OwnerStore
	cache *ttlCache[string]
}

func NewCachedOwners(src OwnerStore, ttl, negTTL time.Duration) *CachedOwners {
	return &CachedOwners{src: src, cache: newTTLCache[string](ttl, negTTL, ErrNoSuchBucket, nil)}
}

func (c *CachedOwners) BucketOwner(ctx context.Context, bucket string) (string, error) {
	return c.cache.get(ctx, bucket, c.src.BucketOwner)
}
