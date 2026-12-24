package tunnel

import (
	"context"
	"encoding/binary"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeWorker does the same as worker/worker.js, but it only has one room.
type fakeWorker struct {
	passed atomic.Int32 // how many packets it passed on

	mu      sync.Mutex
	server  *websocket.Conn
	clients map[*websocket.Conn][]uint64 // with the last two session numbers of each
}

func startWorker(t *testing.T) (*fakeWorker, string) {
	w := &fakeWorker{clients: make(map[*websocket.Conn][]uint64)}
	s := httptest.NewServer(w)
	t.Cleanup(s.Close)
	return w, s.URL
}

func (w *fakeWorker) ServeHTTP(answer http.ResponseWriter, request *http.Request) {
	if strings.HasPrefix(request.UserAgent(), "Go-") { // Cloudflare wants programs to say their name
		answer.WriteHeader(http.StatusForbidden)
		return
	}
	w.mu.Lock()
	server := strings.HasSuffix(request.URL.Path, "/server")
	if !server && w.server == nil {
		w.mu.Unlock()
		answer.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	conn, err := websocket.Accept(answer, request, nil)
	if err == nil && server {
		w.server = conn
	} else if err == nil {
		w.clients[conn] = nil
	}
	w.mu.Unlock()

	for err == nil {
		var b []byte
		if _, b, err = conn.Read(request.Context()); err == nil {
			w.pass(conn, b)
		}
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.clients, conn)
	if w.server == conn {
		w.server = nil
	}
}

func (w *fakeWorker) pass(from *websocket.Conn, b []byte) {
	w.passed.Add(1)
	session := binary.BigEndian.Uint64(b[2:])
	w.mu.Lock()
	defer w.mu.Unlock()
	if from == w.server {
		for client, sessions := range w.clients {
			if slices.Contains(sessions, session) {
				client.Write(context.Background(), websocket.MessageBinary, b)
			}
		}
		return
	}
	if sessions := w.clients[from]; !slices.Contains(sessions, session) {
		w.clients[from] = append([]uint64{session}, sessions...)[:min(len(sessions)+1, 2)]
	}
	if w.server != nil {
		w.server.Write(context.Background(), websocket.MessageBinary, b)
	}
}

// connections returns the connections that are open now.
func (w *fakeWorker) connections() (server *websocket.Conn, clients []*websocket.Conn) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.server, slices.Collect(maps.Keys(w.clients))
}

// startMeeting starts both programs. They only know the Worker. outside returns what tunnel-server thinks is
// its address on the internet. If it is nil, there is no direct way.
func startMeeting(t *testing.T, outside func(server string) string) (string, *Server, *Client, *fakeWorker) {
	w, worker := startWorker(t)
	server := startServerWith(t, "127.0.0.1:0", startEcho(t), worker)
	if outside != nil {
		server.path.mu.Lock()
		server.path.outside = netip.MustParseAddrPort(outside(server.address()))
		server.path.mu.Unlock()
	}
	waitFor(t, "tunnel-server connects to the Worker", func() bool { s, _ := w.connections(); return s != nil })
	addr, client := startClientWith(t, "", worker, testKey)
	return addr, server, client, w
}

// startSTUN is a STUN server. It tells everybody from which address their packets come.
func startSTUN(t *testing.T) string {
	conn := listenUDP(t)
	go func() {
		buf := make([]byte, 100)
		for {
			_, from, err := conn.ReadFromUDPAddrPort(buf)
			if err != nil {
				return
			}
			answer := append([]byte{1, 1, 0, 12}, buf[4:20]...) // then the field with the address, mixed with the cookie
			answer = binary.BigEndian.AppendUint16(append(answer, 0, 0x20, 0, 8, 0, 1), from.Port()^binary.BigEndian.Uint16(buf[4:]))
			for i, part := range from.Addr().AsSlice() {
				answer = append(answer, part^buf[4+i])
			}
			conn.WriteToUDPAddrPort(answer, from)
		}
	}()
	return conn.LocalAddr().String()
}

// Both programs only know the Worker. They must find the direct way, and then nothing more goes through the
// Worker.
func TestDirectWay(t *testing.T) {
	stunServer = startSTUN(t)
	defer func() { stunServer = "" }()
	addr, server, client, w := startMeeting(t, nil)
	if err := client.Reach(); err != nil {
		t.Fatal(err)
	}
	if got, want := client.Way(), "directly, "+server.address(); got != want {
		t.Fatalf("connected %q, want %q", got, want)
	}
	home := netip.MustParseAddrPort(server.address())
	if got := server.path.addresses(); !slices.Equal(got, []netip.AddrPort{home, home}) { // inside and outside
		t.Errorf("tunnel-server has the addresses %v, want two times %v", got, home)
	}
	passed := w.passed.Load()
	echoMany(t, addr, 3, 100_000)
	if n := w.passed.Load() - passed; n != 0 {
		t.Errorf("%d packets went through the Worker", n)
	}
	expectNoStreams(t, server, client)
}

// If there is no direct way, everything must work through the Worker. This also goes for the end of the
// session.
func TestThroughWorker(t *testing.T) {
	addr, server, client, _ := startMeeting(t, nil)
	echoMany(t, addr, 5, 100_000)
	expectNoStreams(t, server, client)
	if way := client.current().address(); way != throughWorker {
		t.Errorf("the client uses %v, so this did not test anything", way)
	}
	client.Close()
	waitFor(t, "tunnel-server ends the session", func() bool { return len(server.current()) == 0 })
}

// If the direct way stops working while ssh is open, it goes on through the Worker. When the direct way works
// again, it is used again.
func TestDirectWayBreaks(t *testing.T) {
	var blocked atomic.Bool
	addr, _, client, _ := startMeeting(t, func(server string) string {
		return startBridge(t, server, func([]byte, bool) []time.Duration {
			if blocked.Load() {
				return nil
			}
			return now
		})
	})
	direct := func() bool { return client.current().address() != throughWorker }
	c := dial(t, "tcp4", addr)
	expectEcho(t, c, "first")
	waitFor(t, "a direct way", direct)
	expectEcho(t, c, "directly")
	blocked.Store(true)
	expectEcho(t, c, "through the Worker")
	if direct() {
		t.Error("the client did not change the way")
	}
	blocked.Store(false)
	waitFor(t, "the direct way again", direct)
	expectEcho(t, c, "directly again")
}

// If the connections to the Worker break while ssh is open, both programs must connect again.
func TestWorkerBreaks(t *testing.T) {
	addr, _, _, w := startMeeting(t, nil)
	c := dial(t, "tcp4", addr)
	expectEcho(t, c, "first")

	old, clients := w.connections()
	old.CloseNow()
	waitFor(t, "tunnel-server connects again", func() bool { s, _ := w.connections(); return s != nil && s != old })
	expectEcho(t, c, "still here")
	clients[0].CloseNow()
	expectEcho(t, c, "and still here")
}

// The home server is off at first. When it is there, the client must find it without a new start.
func TestServerComesLater(t *testing.T) {
	_, worker := startWorker(t)
	addr, client := startClientWith(t, "", worker, testKey)
	if client.Reach() == nil {
		t.Error("tunnel-client says that the home server answers")
	}
	startServerWith(t, "127.0.0.1:0", startEcho(t), worker)
	waitFor(t, "tunnel-client connects", func() bool { return client.Reach() == nil })
	if err := echo(addr, []byte("first")); err != nil {
		t.Error(err)
	}
}

// The address of the Worker can be copied from the browser, or typed without https.
func TestWorkerAddress(t *testing.T) {
	folder := t.TempDir()
	if got := LoadWorker(folder); got != "" {
		t.Errorf("got %q before one was saved", got)
	}
	for _, address := range []string{"tunnel.example.com", "https://tunnel.example.com", "https://tunnel.example.com/"} {
		if err := SaveWorker(folder, address); err != nil {
			t.Fatal(err)
		}
		if got := newWorker(LoadWorker(folder), "room", "client").url; got != "https://tunnel.example.com/room/client" {
			t.Errorf("%s: got %s", address, got)
		}
	}
}
