package daemon

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"github.com/subhn23/anvay/internal/config"
)

// Client connects to the background anvay daemon over its Unix domain socket (or custom dialer).
type Client struct {
	socketPath string
	dialFn     func() (net.Conn, error)
}

func NewClient(socketPath string) (*Client, error) {
	if socketPath == "" {
		p, err := config.SocketPath()
		if err != nil {
			return nil, err
		}
		socketPath = p
	}
	return &Client{
		socketPath: socketPath,
		dialFn: func() (net.Conn, error) {
			return net.DialTimeout("unix", socketPath, 2*time.Second)
		},
	}, nil
}

// NewClientWithDialer creates a Client using a custom net.Conn dialer (e.g., net.Pipe in tests).
func NewClientWithDialer(dialFn func() (net.Conn, error)) *Client {
	return &Client{dialFn: dialFn}
}

func (c *Client) IsRunning() bool {
	conn, err := c.dialFn()
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}

// EnsureBackground starts a detached background daemon if one is not already running.
func (c *Client) EnsureBackground(startPaused bool) (bool, error) {
	if c.IsRunning() {
		return false, nil
	}
	exe, err := os.Executable()
	if err != nil {
		return false, err
	}
	logPath, err := config.DaemonLogPath()
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o755); err != nil {
		return false, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return false, err
	}

	args := []string{"daemon"}
	if startPaused {
		args = append(args, "--paused")
	}
	cmd := exec.Command(exe, args...)
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.Stdin = nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setsid: true,
	}
	if err := cmd.Start(); err != nil {
		_ = logFile.Close()
		return false, fmt.Errorf("spawn background daemon: %w", err)
	}
	_ = logFile.Close()
	_ = cmd.Process.Release()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if c.IsRunning() {
			return true, nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	return true, fmt.Errorf("daemon started but socket %s did not become ready", c.socketPath)
}

func (c *Client) Send(req Request) (*ServerMessage, error) {
	conn, err := c.dialFn()
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	b, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	if _, err := conn.Write(append(b, '\n')); err != nil {
		return nil, err
	}

	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("empty response from daemon")
	}
	var msg ServerMessage
	if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
		return nil, err
	}
	if msg.Type == "error" {
		return &msg, fmt.Errorf("%s", msg.Error)
	}
	return &msg, nil
}

func (c *Client) Status() (*Snapshot, error) {
	msg, err := c.Send(Request{Action: "status"})
	if err != nil {
		return nil, err
	}
	return msg.Snapshot, nil
}

// Subscribe opens a persistent streaming connection for the TUI.
func (c *Client) Subscribe() (<-chan ServerMessage, func(), error) {
	conn, err := c.dialFn()
	if err != nil {
		return nil, nil, err
	}
	b, _ := json.Marshal(Request{Action: "subscribe"})
	if _, err := conn.Write(append(b, '\n')); err != nil {
		_ = conn.Close()
		return nil, nil, err
	}

	ch := make(chan ServerMessage, 64)
	go func() {
		defer close(ch)
		defer conn.Close()
		scanner := bufio.NewScanner(conn)
		scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
		for scanner.Scan() {
			var msg ServerMessage
			if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
				continue
			}
			ch <- msg
		}
	}()

	closeFn := func() {
		_ = conn.Close()
	}
	return ch, closeFn, nil
}
