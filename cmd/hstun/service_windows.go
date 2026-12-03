//go:build windows

package main

import (
	"context"
	"time"

	"golang.org/x/sys/windows/svc"
)

// serviceName is only what the service control manager shows in the log; `sc.exe create` names the real service.
const serviceName = "hstun"

// runMain runs the client as a Windows service when the service control manager started the process (sc.exe create ... binPath=
// "hstun.exe client -config ..."), else as a console program until Ctrl+C. Stop and shutdown requests start the graceful stop.
func runMain(run func(ctx context.Context)) {
	if is, err := svc.IsWindowsService(); err == nil && is {
		if err := svc.Run(serviceName, &winService{run: run}); err != nil {
			fatal(err)
		}
		return
	}
	run(stopContext())
}

type winService struct{ run func(ctx context.Context) }

func (w *winService) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { defer close(done); w.run(ctx) }()
	st <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for {
		select {
		case c := <-req:
			switch c.Cmd {
			case svc.Interrogate:
				st <- c.CurrentStatus
			case svc.Stop, svc.Shutdown:
				st <- svc.Status{State: svc.StopPending, WaitHint: 30000}
				cancel()
				select {
				case <-done:
				case <-time.After(25 * time.Second):
				}
				return false, 0
			}
		case <-done:
			return false, 0
		}
	}
}
