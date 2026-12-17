// Package ipc connects the UI process to the Rust engine over loopback TCP,
// carrying newline-delimited JSON. The client reconnects on its own: the engine
// may start listening after the UI, or restart it.
package ipc

import (
	"bufio"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/winpaste/ui/internal/proto"
)

// Client is a reconnecting link client. Send is safe for concurrent use.
type Client struct {
	addr     string
	addrFile string

	mu sync.Mutex
	w  net.Conn
}

func New(addr string) *Client { return &Client{addr: addr} }

// NewFromFile reads the engine address from path before every connection
// attempt, so a restarted engine on a new port is picked up without a relaunch.
func NewFromFile(path string) *Client { return &Client{addrFile: path} }

// Run connects, then calls onMsg for every line until the connection closes,
// and repeats forever. onMsg runs on the reader goroutine.
func (c *Client) Run(onMsg func(proto.Msg), onConnect func()) {
	var lastErr string
	connectedOnce := false
	misses := 0
	for {
		addr, err := c.currentAddr()
		if err != nil {
			if err.Error() != lastErr {
				lastErr = err.Error()
				log.Printf("ipc: %v", err)
			}
			misses++
			if !connectedOnce && misses > 60 {
				log.Print("ipc: engine never answered; exiting")
				os.Exit(0)
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}
		conn, err := c.open(addr)
		if err != nil {
			// One line per distinct failure: a panel that cannot reach the
			// engine is otherwise invisible in the log.
			if err.Error() != lastErr {
				lastErr = err.Error()
				log.Printf("ipc: %v", err)
			}
			misses++
			// The engine never came up: it is not running, so do not linger as
			// an orphan process.
			if !connectedOnce && misses > 60 {
				log.Print("ipc: engine never answered; exiting")
				os.Exit(0)
			}
			time.Sleep(300 * time.Millisecond)
			continue
		}
		lastErr = ""
		connectedOnce = true
		misses = 0
		c.setWriter(conn)
		log.Printf("ipc: connected to %s", addr)
		if onConnect != nil {
			onConnect()
		}

		sc := bufio.NewScanner(conn)
		sc.Buffer(make([]byte, 64*1024), 8*1024*1024)
		for sc.Scan() {
			line := sc.Bytes()
			if len(line) == 0 {
				continue
			}
			var m proto.Msg
			if err := json.Unmarshal(line, &m); err != nil {
				log.Printf("ipc: bad message: %v", err)
				continue
			}
			onMsg(m)
		}
		if err := sc.Err(); err != nil {
			log.Printf("ipc: read: %v", err)
		}

		c.setWriter(nil)
		_ = conn.Close()
		log.Printf("ipc: disconnected from %s", addr)
		time.Sleep(300 * time.Millisecond)
	}
}

func (c *Client) currentAddr() (string, error) {
	if c.addrFile == "" {
		return c.addr, nil
	}
	b, err := os.ReadFile(c.addrFile)
	if err != nil {
		return "", fmt.Errorf("cannot read %s: %w", c.addrFile, err)
	}
	addr := strings.TrimSpace(string(b))
	if addr == "" {
		return "", fmt.Errorf("%s is empty", c.addrFile)
	}
	return addr, nil
}

func (c *Client) setWriter(conn net.Conn) {
	c.mu.Lock()
	old := c.w
	c.w = conn
	c.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
}

// Send writes one message. It reports the error so callers can log a lost
// paste instead of hanging.
func (c *Client) Send(m proto.Msg) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	b = append(b, '\n')

	c.mu.Lock()
	defer c.mu.Unlock()
	if c.w == nil {
		return fmt.Errorf("ipc: not connected")
	}
	_, err = c.w.Write(b)
	return err
}

func (c *Client) open(addr string) (net.Conn, error) {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return nil, fmt.Errorf("cannot connect to %s: %w", addr, err)
	}
	return conn, nil
}
