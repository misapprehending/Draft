package downloader

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Settings struct{ Workers, DelayMS, ThresholdMiB, Concurrent, LimitKiB int }

func (s Settings) Valid() bool {
	return s.Workers >= 4 && s.Workers <= 8 && s.DelayMS >= 0 && s.DelayMS <= 5000 && s.ThresholdMiB >= 0 && s.ThresholdMiB <= 1048576 && s.Concurrent >= 1 && s.Concurrent <= 8 && s.LimitKiB >= 0 && s.LimitKiB <= 10000000
}

type Chunk struct{ Start, Next, End int64 } // End is exclusive.
type Journal struct {
	Identity string
	Size     int64
	Chunks   []Chunk
}
type Transfer struct {
	Source   Source
	Remote   Remote
	Dir      string
	Private  bool
	Settings Settings
	Report   func([]Chunk)
	Diagnose func(string)
	Resume   []Chunk // in-memory checkpoint for a paused private job
	mu       sync.Mutex
	journal  Journal
	last     time.Time
	nextSlot time.Time
}

// Keep resource selectors intact. Only ignore signing parameters when
// a strong validator and browser scope are also part of the identity.
func resource(raw string) string {
	u, e := url.Parse(raw)
	if e != nil {
		return raw
	}
	q, e := url.ParseQuery(u.RawQuery)
	if e != nil {
		return raw
	}
	signed := false
	for k := range q {
		switch strings.ToLower(k) {
		case "x-amz-signature", "x-goog-signature", "signature":
			signed = true
		}
	}
	if !signed {
		return raw
	}
	for k := range q {
		switch strings.ToLower(k) {
		case "signature", "expires", "key-pair-id", "x-amz-signature", "x-amz-date", "x-amz-expires", "x-amz-credential", "x-amz-security-token", "x-goog-signature", "x-goog-date", "x-goog-expires", "x-goog-credential":
			q.Del(k)
		}
	}
	u.RawQuery = q.Encode()
	return u.String()
}
func Identity(s Source, m Remote) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(fmt.Sprintf("%s\x00%s\x00%s\x00%s\x00%d", s.Scope, resource(s.URL), resource(m.Resource), m.Tag, m.Size))))
}
func (t *Transfer) reset(n int) {
	j := Journal{Identity: Identity(t.Source, t.Remote), Size: t.Remote.Size}
	for i := 0; i < n; i++ {
		a := j.Size / int64(n) * int64(i)
		b := a + j.Size/int64(n)
		if i == n-1 {
			b = j.Size
		}
		j.Chunks = append(j.Chunks, Chunk{a, a, b})
	}
	t.journal = j
}
func (j Journal) valid(id string, size int64) bool {
	if j.Identity != id || j.Size != size || len(j.Chunks) < 1 || len(j.Chunks) > 8 {
		return false
	}
	var p int64
	for _, c := range j.Chunks {
		if c.Start != p || c.Next < c.Start || c.Next > c.End || c.End <= p {
			return false
		}
		p = c.End
	}
	return p == size
}
func Save(path string, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	tmp := path + ".tmp"
	if e = os.WriteFile(tmp, b, 0600); e != nil {
		return e
	}
	return os.Rename(tmp, path)
}
func (t *Transfer) checkpoint(f *os.File, force bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !force && time.Since(t.last) < 2*time.Second {
		return nil
	}
	t.last = time.Now()
	if t.Private {
		return nil
	}
	if e := f.Sync(); e != nil {
		return e
	}
	return Save(filepath.Join(t.Dir, "progress.json"), t.journal)
}
func wait(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (t *Transfer) throttle(ctx context.Context, n int) error {
	if t.Settings.LimitKiB == 0 {
		return ctx.Err()
	}
	t.mu.Lock()
	if t.nextSlot.Before(time.Now()) {
		t.nextSlot = time.Now()
	}
	t.nextSlot = t.nextSlot.Add(time.Duration(int64(n) * 1e9 / (int64(t.Settings.LimitKiB) * 1024)))
	d := time.Until(t.nextSlot)
	t.mu.Unlock()
	return wait(ctx, d)
}
func (t *Transfer) fetch(ctx context.Context, f *os.File, i int, parallel bool) error {
	t.mu.Lock()
	c := t.journal.Chunks[i]
	t.mu.Unlock()
	if c.Next == c.End {
		return nil
	}
	span := ""
	if parallel {
		span = fmt.Sprintf("%d-%d", c.Next, c.End-1)
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	r, e := request(ctx, t.Source, "GET", span, t.Remote.Tag)
	if e != nil {
		return e
	}
	defer r.Body.Close()
	if t.Remote.Resource != "" && resource(r.Request.URL.String()) != resource(t.Remote.Resource) {
		return errChanged
	}
	if t.Remote.Tag != "" && strong(r) != t.Remote.Tag {
		return errChanged
	}
	if parallel {
		if r.StatusCode != 206 || r.ContentLength < 0 {
			return errSequential
		}
		a, b, total, e := parseRange(r.Header.Get("Content-Range"))
		if e != nil || a != c.Next || b != c.End-1 || total != t.Remote.Size {
			return errChanged
		}
	} else if r.StatusCode != 200 {
		return errChanged
	}
	if r.ContentLength >= 0 && r.ContentLength != c.End-c.Next {
		return errChanged
	}
	buf := make([]byte, 128*1024)
	for c.Next < c.End {
		idle := time.AfterFunc(45*time.Second, func() { cancel(context.DeadlineExceeded) })
		n, readErr := io.ReadFull(r.Body, buf[:min(int64(len(buf)), c.End-c.Next)])
		idle.Stop()
		if readErr != nil {
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			return readErr
		}
		if e = t.throttle(ctx, n); e != nil {
			return e
		}
		if _, e = f.WriteAt(buf[:n], c.Next); e != nil {
			return e
		}
		c.Next += int64(n)
		t.mu.Lock()
		t.journal.Chunks[i] = c
		if t.Report != nil {
			t.Report(append([]Chunk(nil), t.journal.Chunks...))
		}
		t.mu.Unlock()
		if e = t.checkpoint(f, false); e != nil {
			return e
		}
	}
	if r.ContentLength < 0 {
		timer := time.AfterFunc(45*time.Second, func() { cancel(context.DeadlineExceeded) })
		defer timer.Stop()
		if n, e := r.Body.Read(buf[:1]); n != 0 || e != io.EOF {
			return errChanged
		}
	}
	return nil
}
func (t *Transfer) parallel(ctx context.Context, f *os.File) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var wg sync.WaitGroup
	var once sync.Once
	var first error
	var worker int
	for i := range t.journal.Chunks {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if wait(ctx, time.Duration(i*t.Settings.DelayMS)*time.Millisecond) != nil {
				return
			}
			if e := t.fetch(ctx, f, i, true); e != nil {
				once.Do(func() { first = e; worker = i + 1; cancel() })
			}
		}()
	}
	wg.Wait()
	if first != nil {
		if t.Diagnose != nil {
			t.Diagnose(fmt.Sprintf("worker %d: %s", worker, FailureReason(first)))
		}
		return first
	}
	return ctx.Err()
}
func (t *Transfer) Run(ctx context.Context) error {
	if t.Remote.Size <= 0 || !t.Settings.Valid() {
		return errChanged
	}
	if e := os.MkdirAll(t.Dir, 0700); e != nil {
		return e
	}
	f, e := os.OpenFile(filepath.Join(t.Dir, "data.part"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return e
	}
	if info.Size() != t.Remote.Size && !t.Private {
		if e = os.Remove(filepath.Join(t.Dir, "progress.json")); e != nil && !os.IsNotExist(e) {
			return e
		}
	}
	if e = f.Truncate(t.Remote.Size); e != nil {
		return e
	}
	if t.Remote.Ranges && t.Remote.Size >= int64(t.Settings.Workers) {
		t.reset(t.Settings.Workers)
		if t.Private && t.Remote.Tag != "" && info.Size() == t.Remote.Size {
			old := Journal{Identity: t.journal.Identity, Size: t.Remote.Size, Chunks: t.Resume}
			if len(old.Chunks) > 1 && old.valid(t.journal.Identity, t.Remote.Size) {
				t.journal = old
			}
		}
		if !t.Private && t.Remote.Tag != "" && info.Size() == t.Remote.Size {
			b, _ := os.ReadFile(filepath.Join(t.Dir, "progress.json"))
			var old Journal
			if json.Unmarshal(b, &old) == nil && len(old.Chunks) > 1 && old.valid(t.journal.Identity, t.Remote.Size) {
				t.journal = old
			}
		}
		if t.Diagnose != nil {
			t.Diagnose(fmt.Sprintf("starting %d range workers", len(t.journal.Chunks)))
		}
		e = t.parallel(ctx, f)

	} else {
		e = errSequential
	}
	if errors.Is(e, errSequential) && ctx.Err() == nil {
		if t.Diagnose != nil {
			t.Diagnose("starting single stream")
		}
		t.reset(1)
		if e = t.checkpoint(f, true); e != nil {
			return e
		}
		e = t.fetch(ctx, f, 0, false)
	}
	if e != nil {
		if errors.Is(e, errChanged) && !t.Private {
			_ = os.Remove(filepath.Join(t.Dir, "progress.json"))
		} else {
			if x := t.checkpoint(f, true); x != nil {
				return x
			}
		}
		return e
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	for _, c := range t.journal.Chunks {
		if c.Next != c.End {
			return io.ErrUnexpectedEOF
		}
	}
	if e = f.Sync(); e != nil {
		return e
	}
	return f.Close()
}
