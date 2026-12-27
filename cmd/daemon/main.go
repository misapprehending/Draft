package main

import (
	"context"
	"draft/internal/ipc"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"sync"
	"time"
)

const configFile = `C:\ProgramData\Draft\config.json`

var impersonate = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

func caller(h windows.Handle) string {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	ok, _, _ := impersonate.Call(uintptr(h))
	if ok == 0 {
		return ""
	}
	defer func() {
		if windows.RevertToSelf() != nil {
			panic("cannot revert pipe identity")
		}
	}()
	var t windows.Token
	if windows.OpenThreadToken(windows.CurrentThread(), windows.TOKEN_QUERY, true, &t) != nil {
		return ""
	}
	defer t.Close()
	return ipc.User(t)
}
func (m *manager) serve(c net.Conn, console bool) {
	defer c.Close()
	c.SetDeadline(time.Now().Add(24 * time.Second))
	raw, e := ipc.Read(c)
	if e != nil {
		return
	}
	h := ipc.Handle(c)
	if caller(h) != m.Owner {
		return
	}
	var t windows.Token
	if !console {
		var pid uint32
		if windows.GetNamedPipeClientProcessId(h, &pid) != nil {
			return
		}
		t, e = ipc.ProcessToken(pid)
		if e != nil {
			return
		}
		defer t.Close()
		if ipc.User(t) != m.Owner {
			return
		}
	}
	var r request
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	_ = ipc.Write(c, m.handle(r, t))
}
func start(ctx context.Context, path string, console bool) (func(), error) {
	b, e := os.ReadFile(path)
	if e != nil {
		return nil, e
	}
	m := &manager{ctx: ctx}
	if e = json.Unmarshal(b, &m.config); e != nil {
		return nil, e
	}
	if m.Staging == "" {
		m.Staging = `C:\ProgramData\Draft\staging`
	}
	if _, e = windows.StringToSid(m.Owner); e != nil {
		return nil, e
	}
	if console && ipc.User(windows.GetCurrentProcessToken()) != m.Owner {
		return nil, fmt.Errorf("wrong console user")
	}
	for _, dir := range []string{m.Downloads, m.Staging} {
		info, e := os.Stat(dir)
		if e != nil || !filepath.IsAbs(dir) || !info.IsDir() {
			return nil, fmt.Errorf("invalid directory")
		}
	}
	extra := ""
	if console {
		extra = "(A;;GA;;;" + m.Owner + ")"
	}
	l, e := winio.ListenPipe(ipc.Pipe, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12019b;;;IU)" + extra})
	if e != nil {
		return nil, e
	}
	m.load()
	return func() {
		var clients sync.WaitGroup
		serveCtx, stop := context.WithCancel(ctx)
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			ticker := time.NewTicker(10 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-serveCtx.Done():
					l.Close()
					return
				case <-ticker.C:
					m.expire()
				}
			}
		}()
		slots := make(chan struct{}, 16)
		for {
			c, e := l.Accept()
			if e != nil {
				break
			}
			select {
			case slots <- struct{}{}:
				clients.Add(1)
				go func() { defer clients.Done(); defer func() { <-slots }(); m.serve(c, console) }()
			default:
				c.Close()
			}
		}
		stop()
		<-stopped
		clients.Wait()
		m.wg.Wait()
		for _, j := range append([]*job(nil), m.jobs...) {
			m.remove(j, j.private)
		}
	}, nil
}

type handler struct{}

func (handler) Execute(_ []string, changes <-chan svc.ChangeRequest, out chan<- svc.Status) (bool, uint32) {
	out <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	run, e := start(ctx, configFile, false)
	if e != nil {
		return true, 1
	}
	done := make(chan struct{})
	go func() { run(); close(done) }()
	active := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	out <- active
	for {
		select {
		case <-done:
			return true, 2
		case r := <-changes:
			switch r.Cmd {
			case svc.Interrogate:
				out <- active
			case svc.Stop, svc.Shutdown:
				out <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
				<-done
				return false, 0
			}
		}
	}
}
func main() {
	service, e := svc.IsWindowsService()
	if e == nil && service {
		e = svc.Run("DraftService", handler{})
	} else if e == nil {
		path := flag.String("config", configFile, "console configuration")
		flag.Parse()
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
		defer cancel()
		var run func()
		run, e = start(ctx, *path, true)
		if e == nil {
			fmt.Println("Draft console ready")
			run()
		}
	}
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
