package tunnel

import (
	"context"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// workerFile has the address of the Worker. It is in the same folder as the keys.
const workerFile = "worker"

// SaveWorker saves the address of the Worker in folder.
func SaveWorker(folder, address string) error {
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(folder, workerFile), []byte(address+"\n"), 0o644)
}

// LoadWorker reads the address of the Worker from folder. It returns nothing if there is none yet.
func LoadWorker(folder string) string {
	text, _ := os.ReadFile(filepath.Join(folder, workerFile))
	return strings.TrimSpace(string(text))
}

// worker is the connection to the Worker (worker/worker.js). What is sent here arrives at the other program.
type worker struct {
	url  string
	line chan []byte                    // packets that wait to be sent
	conn atomic.Pointer[websocket.Conn] // the newest connection, or nil
}

// newWorker prepares a connection. Two programs with the same room meet. side is client or server.
func newWorker(address, room, side string) *worker {
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	return &worker{url: strings.TrimRight(address, "/") + "/" + room + "/" + side, line: make(chan []byte, 256)}
}

// send puts a packet in line. If there is no room or no connection it gets lost, like on the internet.
func (w *worker) send(b []byte) {
	select {
	case w.line <- b:
	default:
	}
}

// run keeps a connection open until ctx ends, and passes the packets that arrive to handler.
func (w *worker) run(ctx context.Context, handler func(b []byte)) {
	var wait time.Duration
	failing := false
	for {
		start := time.Now()
		err := w.connect(ctx, handler)
		var offline *url.Error
		switch {
		case errors.As(err, &offline): // there was no answer. Maybe the Wi-Fi is back soon
			err, wait = offline.Err, time.Second
		case time.Since(start) > time.Minute: // it worked for a while, so try again right away
			wait = 0
		default: // Cloudflare counts every try, so wait longer and longer
			wait = min(2*wait+time.Second, time.Minute)
		}
		if err != nil && !failing && ctx.Err() == nil { // only log the first one
			log.Printf("not connected to the Worker: %v", err)
		}
		failing = err != nil
		select {
		case <-time.After(wait):
		case <-ctx.Done():
			return
		}
	}
}

// connect opens a connection and uses it until it breaks. It returns an error if it could not open one.
func (w *worker) connect(ctx context.Context, handler func(b []byte)) error {
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	short, stopShort := context.WithTimeout(ctx, 4*time.Second)
	defer stopShort()
	conn, answer, err := websocket.Dial(short, w.url, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": {"home-tunnel/1.0"}}, // Cloudflare wants programs to say their name
	})
	if answer != nil && answer.StatusCode == http.StatusServiceUnavailable {
		return errors.New("the home server is not there. Is it on, is tunnel-server running, and does it have the key of this computer and the address of the Worker?")
	}
	if err != nil {
		return err
	}
	defer conn.CloseNow()
	w.conn.Store(conn)
	log.Print("connected to the Worker")

	go func() {
		ticker := time.NewTicker(pingEvery) // a quiet connection would be closed
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				w.check()
			case <-ctx.Done():
				return
			}
		}
	}()
	go func() {
		for {
			select {
			case b := <-w.line:
				conn.Write(ctx, websocket.MessageBinary, b)
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return nil
		}
		handler(b)
	}
}

// check waits for an answer from the Worker. If there is none, the connection is dead, for example because
// the client is in another Wi-Fi now. Then it closes it, and run opens a new one.
func (w *worker) check() {
	conn := w.conn.Load()
	if conn == nil {
		return
	}
	ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
	defer stop()
	if conn.Ping(ctx) != nil {
		conn.CloseNow()
	}
}
