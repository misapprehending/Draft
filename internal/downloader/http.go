package downloader

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var (
	ErrAuth       = errors.New("needs_reauth")
	errSequential = errors.New("range unavailable")
	errChanged    = errors.New("file changed")
	errEncoded    = errors.New("encoded response")
	errRedirect   = errors.New("unsafe redirect")
	errDowngrade  = errors.New("HTTPS downgrade")
	errInvalidURL = errors.New("invalid URL")
)

type httpStatus int

func (s httpStatus) Error() string { return fmt.Sprintf("HTTP %d", int(s)) }

func (s httpStatus) Is(target error) bool {
	switch s {
	case 401, 403, 410:
		return target == ErrAuth
	case 416, 501:
		return target == errSequential
	case 412:
		return target == errChanged
	}
	return false
}

// Never format arbitrary errors here. Transport and filesystem errors contain URLs or paths.
func FailureReason(err error) string {
	var status httpStatus
	var dns *net.DNSError
	var cert *tls.CertificateVerificationError
	var errno syscall.Errno
	var network net.Error
	switch {
	case errors.As(err, &status):
		return status.Error()
	case errors.Is(err, errRedirect):
		return errRedirect.Error()
	case errors.Is(err, errDowngrade):
		return errDowngrade.Error()
	case errors.Is(err, errInvalidURL):
		return errInvalidURL.Error()
	case errors.Is(err, context.DeadlineExceeded):
		return "timed out"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errChanged):
		return "resource changed or invalid range"
	case errors.Is(err, errSequential):
		return "range unavailable"
	case errors.Is(err, errEncoded):
		return "encoded response"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "response ended early"
	case errors.As(err, &dns):
		return "DNS lookup failed"
	case errors.As(err, &cert):
		return "TLS certificate rejected"
	case errors.As(err, &errno):
		return fmt.Sprintf("Windows error %d", uint32(errno))
	case errors.As(err, &network) && network.Timeout():
		return "timed out"
	case errors.Is(err, os.ErrPermission):
		return "permission denied"
	case errors.As(err, &network):
		return "network request failed"
	default:
		return "failed"
	}
}
func ProbeReason(err error) string { return "Probe " + FailureReason(err) }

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
		return errRedirect
	}
	prev := via[len(via)-1].URL
	if prev.Scheme == "https" && r.URL.Scheme != "https" {
		return errDowngrade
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
		return nil, errInvalidURL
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
		e = errEncoded
	default:
		e = httpStatus(res.StatusCode)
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
