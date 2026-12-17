package daemon

import (
	"net"
	"path/filepath"
	"testing"
	"time"
)

func TestDaemonSubscribePauseResumeDetachAndStop(t *testing.T) {
	t.Setenv("ANVAY_CONFIG_DIR", t.TempDir())
	stateDir := t.TempDir()
	t.Setenv("ANVAY_STATE_DIR", stateDir)

	srv, err := NewServer(Options{
		StartPaused:  true,
		PreventSleep: false,
		SocketPath:   filepath.Join(stateDir, "a.sock"),
		PIDPath:      filepath.Join(stateDir, "d.pid"),
		LockPath:     filepath.Join(stateDir, "o.lock"),
	})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.StartScheduler()
	defer srv.Shutdown()

	client := NewClientWithDialer(func() (net.Conn, error) {
		c1, c2 := net.Pipe()
		go srv.ServeConn(c2)
		return c1, nil
	})

	subCh, closeSub, err := client.Subscribe()
	if err != nil {
		t.Fatalf("Subscribe: %v", err)
	}

	// Initial snapshot arrives immediately.
	msg := <-subCh
	if msg.Type != "snapshot" || msg.Snapshot == nil || msg.Snapshot.State != StatePaused {
		t.Fatalf("unexpected initial snapshot: %+v", msg)
	}

	// Resume transitions state to running.
	if _, err := client.Send(Request{Action: "resume"}); err != nil {
		t.Fatalf("resume: %v", err)
	}
	snap, err := client.Status()
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if snap.State != StateRunning {
		t.Fatalf("expected running after resume, got %s", snap.State)
	}

	// Detach UI subscriber does NOT stop daemon.
	closeSub()
	select {
	case <-srv.rootCtx.Done():
		t.Fatalf("daemon stopped when UI detached")
	case <-time.After(50 * time.Millisecond):
	}

	// Re-attaching a new subscriber sees live running state.
	subCh2, closeSub2, err := client.Subscribe()
	if err != nil {
		t.Fatalf("re-Subscribe: %v", err)
	}
	defer closeSub2()
	msg2 := <-subCh2
	if msg2.Snapshot == nil || msg2.Snapshot.State != StateRunning {
		t.Fatalf("expected running state on reattach, got %+v", msg2)
	}

	// Stop shuts down the entire daemon process cleanly.
	if _, err := client.Send(Request{Action: "stop"}); err != nil {
		t.Fatalf("stop: %v", err)
	}
	select {
	case <-srv.rootCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatalf("daemon did not shut down after stop")
	}
}
