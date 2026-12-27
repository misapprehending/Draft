package main

import (
	"context"
	"draft/internal/ipc"
	"errors"
	"fmt"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"net"
	"os"
	"time"
)

func trusted(c net.Conn) bool {
	var pid uint32
	if windows.GetNamedPipeServerProcessId(ipc.Handle(c), &pid) != nil {
		return false
	}
	if len(os.Args) > 1 && os.Args[1] == "-console" {
		t, e := ipc.ProcessToken(pid)
		if e != nil {
			return false
		}
		defer t.Close()
		return ipc.User(t) != "" && ipc.User(t) == ipc.User(windows.GetCurrentProcessToken())
	}
	scm, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return false
	}
	defer windows.CloseServiceHandle(scm)
	name, _ := windows.UTF16PtrFromString("DraftService")
	h, e := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS)
	if e != nil {
		return false
	}
	defer windows.CloseServiceHandle(h)
	status, e := (&mgr.Service{Handle: h}).Query()
	return e == nil && status.State == svc.Running && status.ProcessId == pid
}
func exchange() error {
	b, e := ipc.Read(os.Stdin)
	if e != nil {
		return e
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c, e := winio.DialPipeAccessImpLevel(ctx, ipc.Pipe, ipc.Access, winio.PipeImpLevelIdentification)
	if e != nil {
		return e
	}
	defer c.Close()
	if !trusted(c) {
		return errors.New("untrusted server")
	}
	c.SetDeadline(time.Now().Add(25 * time.Second))
	if e = ipc.Write(c, b); e != nil {
		return e
	}
	reply, e := ipc.Read(c)
	if e != nil {
		return e
	}
	return ipc.Write(os.Stdout, reply)
}
func main() {
	if e := exchange(); e != nil {
		if len(os.Args) > 1 && os.Args[1] == "-console" {
			fmt.Fprintln(os.Stderr, e)
		}
		_ = ipc.Write(os.Stdout, map[string]string{"Error": "Service unavailable"})
	}
}
