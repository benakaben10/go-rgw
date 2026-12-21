package main

import (
	"bufio"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
)

// getKey la mot object da co de GET trong che do tron PUT + GET (G2).
type getKey struct{ bucket, key string }

// parseGetKeys doc file key: moi dong "key" (bucket = def) hoac "bucket<TAB>key" (file -keys cua che do -mix).
func parseGetKeys(lines []string, def string) []getKey {
	var ks []getKey
	for _, l := range lines {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		if b, k, ok := strings.Cut(l, "\t"); ok {
			ks = append(ks, getKey{b, k})
		} else {
			ks = append(ks, getKey{def, l})
		}
	}
	return ks
}

func readGetKeys(path, def string, maxKeys int) ([]getKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		lines = append(lines, sc.Text())
	}
	ks := parseGetKeys(lines, def)
	if len(ks) == 0 {
		return nil, fmt.Errorf("-getkeys %s: khong co key", path)
	}
	if maxKeys > 0 && len(ks) > maxKeys {
		ks = ks[:maxKeys]
	}
	return ks, nil
}

// isGet: request nay la GET (xac suat frac). frac <= 0: khong bao gio.
func isGet(r *rand.Rand, frac float64) bool { return frac > 0 && r.Float64() < frac }

// pickGetKey chon deu ngau nhien mot key cu (object nap truoc, da flush: doc nguoi, khong phai object vua ghi).
func pickGetKey(r *rand.Rand, ks []getKey) getKey { return ks[r.IntN(len(ks))] }
