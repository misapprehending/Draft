package downloader

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"golang.org/x/sys/windows"
)

func ValidName(s string) bool {
	return s != "" && len(s) < 225 && filepath.IsLocal(s) && filepath.Base(s) == s &&
		!strings.ContainsAny(s, "<>:\"/\\|?*") && strings.TrimRight(s, " .") == s && strings.IndexFunc(s, func(r rune) bool { return r < 32 }) < 0
}
func move(src, dir, name string) (string, error) {
	if !ValidName(name) {
		return "", os.ErrInvalid
	}
	a, e := windows.UTF16PtrFromString(src)
	if e != nil {
		return "", e
	}
	ext := filepath.Ext(name)
	if ext == name {
		ext = ""
	}
	for i := 0; i < 10000; i++ {
		dest := name
		if i > 0 {
			dest = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		b, e := windows.UTF16PtrFromString(filepath.Join(dir, dest))
		if e != nil {
			return "", e
		}
		e = windows.MoveFileEx(a, b, 0)
		if errors.Is(e, windows.ERROR_ALREADY_EXISTS) || errors.Is(e, windows.ERROR_FILE_EXISTS) {
			continue
		}
		return dest, e
	}
	return "", os.ErrExist
}

type reader struct {
	ctx context.Context
	src io.Reader
}

func (r reader) Read(p []byte) (int, error) {
	if r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	return r.src.Read(p)
}
func mark(path string) error {
	return os.WriteFile(path+":Zone.Identifier", []byte("[ZoneTransfer]\r\nZoneId=3\r\n"), 0600)
}

// Run all operations involving the user-controlled destination as that user.
// Staging itself is accessible only to SYSTEM and administrators.
func Publish(ctx context.Context, token windows.Token, sid, src, dir, name string, size int64) (string, error) {
	if !ValidName(name) {
		return "", os.ErrInvalid
	}
	info, e := os.Stat(src)
	if e != nil {
		return "", e
	}
	if info.Size() != size {
		return "", errChanged
	}
	if e = mark(src); e != nil {
		return "", e
	}
	if token != 0 {
		sd, e := windows.SecurityDescriptorFromString("D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FA;;;" + sid + ")")
		if e != nil {
			return "", e
		}
		acl, _, e := sd.DACL()
		if e != nil {
			return "", e
		}
		if e = windows.SetNamedSecurityInfo(src, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); e != nil {
			return "", e
		}
		runtime.LockOSThread()
		if e = windows.SetThreadToken(nil, token); e != nil {
			runtime.UnlockOSThread()
			return "", e
		}
		defer func() {
			if windows.RevertToSelf() != nil {
				panic("cannot revert impersonation")
			}
			runtime.UnlockOSThread()
		}()
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	dest, e := move(src, dir, name)
	if !errors.Is(e, windows.ERROR_NOT_SAME_DEVICE) {
		return dest, e
	}
	in, e := os.Open(src)
	if e != nil {
		return "", e
	}
	defer in.Close()
	tmp, e := os.CreateTemp(dir, ".draft-*.part")
	if e != nil {
		return "", e
	}
	path := tmp.Name()
	defer func() {
		tmp.Close()
		if path != "" {
			os.Remove(path)
		}
	}()
	n, e := io.Copy(tmp, reader{ctx, in})
	if e != nil {
		return "", e
	}
	if n != size {
		return "", io.ErrUnexpectedEOF
	}
	if e = tmp.Sync(); e != nil {
		return "", e
	}
	if e = tmp.Close(); e != nil {
		return "", e
	}
	if e = mark(path); e != nil {
		return "", e
	}
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	dest, e = move(path, dir, name)
	if e == nil {
		path = ""
	} // caller removes protected staging directory
	return dest, e
}
