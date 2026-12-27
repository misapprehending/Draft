package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var (
	ErrAuth       = errors.New("needs_reauth")
	errSequential = errors.New("range unavailable")
	errChanged    = errors.New("file changed")
)

type Source struct {
	URL     string
	Headers map[string]string
	Scope   string
}
type Remote struct {
	Size          int64
	Tag, Resource string
	Ranges        bool
}

func redirect(r *http.Request, via []*http.Request) error {
	if len(via) >= 8 || r.URL.User != nil {
		return errors.New("unsafe redirect")
	}
	prev := via[len(via)-1].URL
	if prev.Scheme == "https" && r.URL.Scheme != "https" {
		return errors.New("downgrade")
	}
	// Go can restore original headers on later hops. Once outside the
	// original origin, never restore credentials or an automatic Referer.
	for _, v := range via {
		if v.URL.Scheme != r.URL.Scheme || !strings.EqualFold(v.URL.Host, r.URL.Host) {
			for _, h := range []string{"Cookie", "Authorization", "Referer", "User-Agent"} {
				r.Header.Del(h)
			}
			break
		}
	}
	return nil
}

func request(ctx context.Context, s Source, method, span, tag string) (*http.Response, error) {
	u, e := url.Parse(s.URL)
	if e != nil || u.User != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, errors.New("invalid URL")
	}
	r, e := http.NewRequestWithContext(ctx, method, s.URL, nil)
	if e != nil {
		return nil, e
	}
	for _, h := range []string{"Cookie", "Authorization", "User-Agent", "Referer"} {
		if v := s.Headers[h]; v != "" {
			r.Header.Set(h, v)
		}
	}
	r.Header.Set("Accept-Encoding", "identity")
	if span != "" {
		r.Header.Set("Range", "bytes="+span)
	}
	if tag != "" {
		r.Header.Set("If-Match", tag)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.Proxy = nil
	tr.DisableKeepAlives = true
	tr.ResponseHeaderTimeout = 15 * time.Second
	c := http.Client{Transport: tr, CheckRedirect: redirect}
	res, e := c.Do(r)
	if e != nil {
		return nil, e
	}
	switch res.StatusCode {
	case 200, 206:
		if enc := res.Header.Get("Content-Encoding"); enc == "" || enc == "identity" {
			return res, nil
		}
		e = errors.New("encoded response")
	case 401, 403, 410:
		e = ErrAuth
	case 416, 501:
		e = errSequential
	case 412:
		e = errChanged
	default:
		e = fmt.Errorf("HTTP %d", res.StatusCode)
	}
	res.Body.Close()
	return nil, e
}

func parseRange(v string) (int64, int64, int64, error) {
	bad := errors.New("invalid Content-Range")
	if !strings.HasPrefix(v, "bytes ") {
		return 0, 0, 0, bad
	}
	pair, total, ok := strings.Cut(v[6:], "/")
	if !ok {
		return 0, 0, 0, bad
	}
	a, b, ok := strings.Cut(pair, "-")
	if !ok {
		return 0, 0, 0, bad
	}
	var n [3]int64
	for i, x := range []string{a, b, total} {
		y, e := strconv.ParseUint(x, 10, 63)
		if e != nil {
			return 0, 0, 0, bad
		}
		n[i] = int64(y)
	}
	if n[0] > n[1] || n[1] >= n[2] {
		return 0, 0, 0, bad
	}
	return n[0], n[1], n[2], nil
}
func strong(r *http.Response) string {
	t := r.Header.Get("ETag")
	if len(t) >= 2 && t[0] == '"' && t[len(t)-1] == '"' {
		return t
	}
	return ""
}
func Probe(ctx context.Context, s Source) (Remote, error) {
	ctx, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	m := Remote{Size: -1}
	h, e := request(ctx, s, "HEAD", "", "")
	if e == nil {
		h.Body.Close()
		m = Remote{h.ContentLength, strong(h), h.Request.URL.String(), strings.EqualFold(h.Header.Get("Accept-Ranges"), "bytes")}
		if m.Size > 0 && m.Ranges {
			return m, nil
		}
	}
	r, e := request(ctx, s, "GET", "0-0", "")
	if errors.Is(e, errSequential) {
		r, e = request(ctx, s, "GET", "", "")
	}
	if e != nil {
		return Remote{}, e
	}
	defer r.Body.Close()
	n := r.ContentLength
	if r.StatusCode == 206 {
		a, b, size, e := parseRange(r.Header.Get("Content-Range"))
		if e != nil || a != 0 || b != 0 {
			return Remote{}, errChanged
		}
		n = size
		if _, e = io.ReadFull(r.Body, make([]byte, 1)); e != nil {
			return Remote{}, e
		}
	} else if n < 0 && m.Resource == r.Request.URL.String() {
		n = m.Size
	}
	return Remote{n, strong(r), r.Request.URL.String(), r.StatusCode == 206}, nil
}
