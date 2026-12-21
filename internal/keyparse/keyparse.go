// Package keyparse tach ID source, thoi diem va phan duoi tu object key theo mau
// cau hinh cho tung bucket, vi du "{source}/{yyyymmddhhmmss}/{rest}".
package keyparse

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

// Key la ket qua tach mot object key.
type Key struct {
	Raw    string    // key nguyen ban, da URL-decode
	Source string    // ID source
	Time   time.Time // thoi diem trong key, hieu la UTC
	Rest   string    // phan duoi sau segment thoi gian (co the chua "/")
	// TimeSeg la segment thoi gian nguyen ban; dateLen la so ky tu phan ngay o dau segment.
	TimeSeg string
	dateLen int
}

// Suffix la khoa omap trong object index (source, ngay): phan con lai cua key sau khi bo
// source va ngay, vi du "233507/xxxxxxx.bin" voi key "obj-00123/20261212233507/xxxxxxx.bin".
// Khoa sap xep theo thoi gian trong ngay.
func (k Key) Suffix() string {
	s := k.TimeSeg[k.dateLen:]
	if k.Rest != "" {
		s += "/" + k.Rest
	}
	return s
}

// Day tra ngay ghi dang yyyymmdd, dung lam khoa index (source, ngay).
func (k Key) Day() string { return k.Time.Format("20060102") }

// Hour tra gio ghi dang yyyymmddhh, dung cho cua so blob theo gio.
func (k Key) Hour() string { return k.Time.Format("2006010215") }

// ErrNoMatch nghia la key khong khop mau; s3api tra 400.
var ErrNoMatch = errors.New("keyparse: key khong khop mau")

type tokKind int

const (
	tokSource tokKind = iota
	tokTime
	tokRest
	tokLiteral
)

type token struct {
	kind    tokKind
	layout  string // layout time.Parse cho tokTime
	digits  int    // so ky tu cua segment thoi gian
	dateLen int    // so ky tu phan ngay o dau segment
	lit     string // cho tokLiteral
}

// Cac dang thoi gian duoc ho tro. Ten token viet theo kieu thuong dung trong tai lieu;
// "mm" sau "dd" va "hh" la phut.
var timeTokens = map[string]string{
	"yyyymmddhhmmss": "20060102150405",
	"yyyymmddhhmm":   "200601021504",
	"yyyymmddhh":     "2006010215",
	"yyyymmdd":       "20060102",
	"yyyy-mm-dd":     "2006-01-02",
}

// Pattern la mau da bien dich.
type Pattern struct {
	src  string
	toks []token
}

// Compile bien dich mau. Mau phai co dung mot {source}, dung mot token thoi gian;
// {rest} neu co phai o cuoi.
func Compile(src string) (*Pattern, error) {
	if src == "" {
		return nil, errors.New("keyparse: mau rong")
	}
	p := &Pattern{src: src}
	var nSource, nTime int
	segs := strings.Split(src, "/")
	for i, s := range segs {
		switch {
		case s == "{source}":
			nSource++
			p.toks = append(p.toks, token{kind: tokSource})
		case s == "{rest}":
			if i != len(segs)-1 {
				return nil, fmt.Errorf("keyparse: {rest} phai o cuoi mau %q", src)
			}
			p.toks = append(p.toks, token{kind: tokRest})
		case strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}"):
			layout, ok := timeTokens[s[1:len(s)-1]]
			if !ok {
				return nil, fmt.Errorf("keyparse: token khong ho tro %q", s)
			}
			nTime++
			dl := 8
			if strings.HasPrefix(layout, "2006-01-02") {
				dl = 10
			}
			p.toks = append(p.toks, token{kind: tokTime, layout: layout, digits: len(layout), dateLen: dl})
		case strings.ContainsAny(s, "{}"):
			return nil, fmt.Errorf("keyparse: segment khong hop le %q", s)
		default:
			p.toks = append(p.toks, token{kind: tokLiteral, lit: s})
		}
	}
	if nSource != 1 || nTime != 1 {
		return nil, fmt.Errorf("keyparse: mau %q can dung mot {source} va mot token thoi gian", src)
	}
	return p, nil
}

// String tra mau goc.
func (p *Pattern) String() string { return p.src }

// Parse tach key. Key khong khop mau tra ErrNoMatch.
func (p *Pattern) Parse(key string) (Key, error) {
	out := Key{Raw: key}
	rest := key
	for i, t := range p.toks {
		last := i == len(p.toks)-1
		if t.kind == tokRest {
			if rest == "" {
				return Key{}, ErrNoMatch
			}
			out.Rest = rest
			return out, nil
		}
		seg := rest
		if j := strings.IndexByte(rest, '/'); j >= 0 {
			seg, rest = rest[:j], rest[j+1:]
			if last {
				return Key{}, ErrNoMatch // con du segment ma mau da het
			}
		} else {
			rest = ""
			if !last {
				return Key{}, ErrNoMatch
			}
		}
		switch t.kind {
		case tokLiteral:
			if seg != t.lit {
				return Key{}, ErrNoMatch
			}
		case tokSource:
			if seg == "" || seg == "." || seg == ".." {
				return Key{}, ErrNoMatch
			}
			out.Source = seg
		case tokTime:
			if len(seg) != t.digits {
				return Key{}, ErrNoMatch
			}
			ts, err := time.ParseInLocation(t.layout, seg, time.UTC)
			if err != nil {
				return Key{}, ErrNoMatch
			}
			out.Time, out.TimeSeg, out.dateLen = ts, seg, t.dateLen
		}
	}
	return out, nil
}
