package ipc

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"golang.org/x/sys/windows"
	"io"
	"net"
)

const Pipe = `\\.\pipe\draft`
const Access = 0x12019b                // file read/write without FILE_CREATE_PIPE_INSTANCE
func Handle(c net.Conn) windows.Handle { return windows.Handle(c.(interface{ Fd() uintptr }).Fd()) }
func Read(r io.Reader) (json.RawMessage, error) {
	var n uint32
	if e := binary.Read(r, binary.LittleEndian, &n); e != nil {
		return nil, e
	}
	if n == 0 || n > 1024*1024 {
		return nil, errors.New("bad frame")
	}
	b := make([]byte, n)
	_, e := io.ReadFull(r, b)
	return b, e
}
func Write(w io.Writer, v any) error {
	b, e := json.Marshal(v)
	if e != nil {
		return e
	}
	if len(b) > 1024*1024 {
		return errors.New("oversized frame")
	}
	if e = binary.Write(w, binary.LittleEndian, uint32(len(b))); e != nil {
		return e
	}
	_, e = w.Write(b)
	return e
}
func User(t windows.Token) string {
	u, e := t.GetTokenUser()
	if e != nil {
		return ""
	}
	return u.User.Sid.String()
}
func ProcessToken(pid uint32) (windows.Token, error) {
	p, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if e != nil {
		return 0, e
	}
	defer windows.CloseHandle(p)
	var t windows.Token
	e = windows.OpenProcessToken(p, windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &t)
	return t, e
}
