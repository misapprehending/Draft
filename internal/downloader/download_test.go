package downloader

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRange(t *testing.T) {
	a, b, n, e := parseRange("bytes 0-15/16")
	if e != nil || a != 0 || b != 15 || n != 16 {
		t.Fatal(a, b, n, e)
	}
	for _, v := range []string{"bytes */20", "bytes 0-20/20", "bytes -1-2/3", "bytes 3-2/5", "bytes 0-0/*", "bytes 0-1/3x", "bytes 0-1/9999999999999999999999"} {
		if _, _, _, e := parseRange(v); e == nil {
			t.Fatal(v)
		}
	}
}
func TestRedirect(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for _, key := range []string{"Cookie", "Authorization", "Referer"} {
			if r.Header.Get(key) != "" {
				t.Error("cross-origin header", key)
			}
		}
		w.Write([]byte("ok"))
	}))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") == "" || r.Header.Get("Authorization") == "" {
			t.Error("missing credentials")
		}
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/continue", 302)
			return
		}
		http.Redirect(w, r, target.URL+"?X-Amz-Signature=private", 302)
	}))
	defer origin.Close()
	r, e := request(t.Context(), Source{origin.URL, map[string]string{"Cookie": "id=x", "Authorization": "Bearer test", "Referer": origin.URL}, "test"}, "GET", "", "")
	if e != nil {
		t.Fatal(e)
	}
	r.Body.Close()
}
func TestJournal(t *testing.T) {
	tr := Transfer{Source: Source{"https://site.test/file?Signature=secret", map[string]string{"Cookie": "secret", "Authorization": "secret"}, "profile"}, Remote: Remote{Size: 50, Tag: "secret", Resource: "https://site.test/file?secret"}}
	tr.reset(4)
	b, e := json.Marshal(tr.journal)
	if e != nil || strings.ContainsAny(string(b), "@?") || strings.Contains(string(b), "secret") {
		t.Fatal("journal leak")
	}
	var j Journal
	if json.Unmarshal(b, &j) != nil || !j.valid(tr.journal.Identity, 50) {
		t.Fatal("round trip")
	}
	j.Chunks[1].Next = -1
	if j.valid(j.Identity, 50) {
		t.Fatal("invalid offset")
	}
}
func TestCollision(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"x.zip", "x (1).zip", "x (2).zip"} {
		p := filepath.Join(d, "tmp")
		if e := os.WriteFile(p, []byte(name), 0600); e != nil {
			t.Fatal(e)
		}
		got, e := move(p, d, "x.zip")
		if got != name || e != nil {
			t.Fatal(got, e)
		}
	}
	b, _ := os.ReadFile(filepath.Join(d, "x.zip"))
	if string(b) != "x.zip" {
		t.Fatal("overwritten")
	}
	for _, bad := range []string{"../bad", "NUL", "file:ads", "x.", "..", "C:\\bad"} {
		if ValidName(bad) {
			t.Fatal(bad)
		}
	}
}
func TestTransfers(t *testing.T) {
	data := bytes.Repeat([]byte("Draft"), 120001)
	for _, mode := range []int{206, 416, 501, 200, 403, 405} {
		t.Run(fmt.Sprint(mode), func(t *testing.T) {
			var ranges atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if mode == 405 && r.Method == "HEAD" {
					w.WriteHeader(405)
					return
				}
				w.Header().Set("ETag", "\"one\"")
				w.Header().Set("Accept-Ranges", "bytes")
				span := r.Header.Get("Range")
				if span != "" && mode != 200 {
					ranges.Add(1)
					if mode != 206 && mode != 405 {
						w.WriteHeader(mode)
						return
					}
					var a, b int
					fmt.Sscanf(span, "bytes=%d-%d", &a, &b)
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
					w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
					w.WriteHeader(206)
					w.Write(data[a : b+1])
					return
				}
				w.Header().Set("Content-Length", fmt.Sprint(len(data)))
				if r.Method != "HEAD" {
					w.Write(data)
				}
			}))
			defer server.Close()
			tr := Transfer{Source: Source{URL: server.URL}, Dir: t.TempDir(), Settings: Settings{Workers: 4, Concurrent: 1}}
			var e error
			tr.Remote, e = Probe(t.Context(), tr.Source)
			if e != nil {
				t.Fatal(e)
			}
			e = tr.Run(t.Context())
			if mode == 403 {
				if !errors.Is(e, ErrAuth) {
					t.Fatal(e)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			got, _ := os.ReadFile(filepath.Join(tr.Dir, "data.part"))
			if !bytes.Equal(data, got) {
				t.Fatal("mismatch")
			}
			if mode == 206 && ranges.Load() != 4 {
				t.Fatal("wrong worker count")
			}
		})
	}
}
func TestResume(t *testing.T) {
	data := bytes.Repeat([]byte("draft"), 400000)
	var resumed atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var a, b int
		fmt.Sscanf(r.Header.Get("Range"), "bytes=%d-%d", &a, &b)
		if a > 0 && a < 500000 {
			resumed.Store(true)
		}
		w.Header().Set("ETag", "\"v1\"")
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", a, b, len(data)))
		w.Header().Set("Content-Length", fmt.Sprint(b-a+1))
		w.WriteHeader(206)
		w.Write(data[a : b+1])
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tr := Transfer{Source: Source{URL: srv.URL}, Remote: Remote{Size: int64(len(data)), Ranges: true, Tag: "\"v1\""}, Dir: t.TempDir(), Settings: Settings{Workers: 4, Concurrent: 1, DelayMS: 100}, Report: func([]Chunk) { cancel() }}
	if tr.Run(ctx) == nil {
		t.Fatal("not canceled")
	}
	tr.Report = nil
	if e := tr.Run(t.Context()); e != nil || !resumed.Load() {
		t.Fatal("failed to resume", e)
	}
	b, _ := os.ReadFile(filepath.Join(tr.Dir, "data.part"))
	if !bytes.Equal(data, b) {
		t.Fatal("resume mismatch")
	}
}
