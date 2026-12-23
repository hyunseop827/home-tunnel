package secure

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"math/bits"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"testing"

	"tunnel/internal/packet"
)

func newKey() (key SecretKey) {
	rand.Read(key[:])
	return key
}

func unknown(uint64) bool { return false }

// start makes a session and returns the keys of both sides.
func start(t testing.TB) (mac, server *Keys) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	helloOK, server, err := Answer(key.Public(), hello.Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	mac, _, err = hello.Finish(helloOK)
	if err != nil {
		t.Fatal(err)
	}
	return mac, server
}

// What one side encrypts, the other side must be able to read. This goes for both directions.
func TestSession(t *testing.T) {
	mac, server := start(t)
	for i := range uint64(3) {
		for _, side := range []struct{ from, to *Keys }{{mac, server}, {server, mac}} {
			sent, b := side.from.Seal([]byte("ls"))
			number, content, err := side.to.Open(b)
			if err != nil || string(content) != "ls" || number != sent || number != i+1 {
				t.Errorf("got %q with number %d (%v), want number %d", content, number, err, i+1)
			}
			if bytes.Contains(b, []byte("ls")) {
				t.Errorf("the text is readable in %q", b)
			}
		}
	}
}

// The sizes must be as written in the document, and no packet may be too large.
func TestSizes(t *testing.T) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	helloOK, keys, err := Answer(key.Public(), hello.Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	data := packet.Packet{Type: packet.Data, Data: make([]byte, packet.MaxData)}
	_, largest := keys.Seal(data.Encode())
	if len(hello.Packet) != 74 || len(helloOK) != 67 || len(largest) != 1193 || len(largest) > packet.MaxSize {
		t.Errorf("HELLO has %d bytes, HELLO_OK %d, the largest packet %d", len(hello.Packet), len(helloOK), len(largest))
	}
}

// HELLO_OK must tell if tunnel-server still knows the old session.
func TestOldSession(t *testing.T) {
	key := newKey()
	for _, old := range []uint64{0, 5, 6} {
		hello := NewHello(key, 7, old)
		helloOK, _, err := Answer(key.Public(), hello.Packet, func(session uint64) bool { return session == 5 })
		if err != nil {
			t.Fatal(err)
		}
		if _, known, err := hello.Finish(helloOK); err != nil || known != (old == 5) {
			t.Errorf("old session %d: known is %v (%v)", old, known, err)
		}
	}
}

// Another key does not get an answer. And somebody who does not know the public key of the Mac cannot
// pretend to be the home server.
func TestOtherKey(t *testing.T) {
	hello := NewHello(newKey(), 7, 0)
	if _, _, err := Answer(newKey().Public(), hello.Packet, unknown); err == nil {
		t.Error("tunnel-server accepted a HELLO that was made with another key")
	}

	// The wrong server can only answer a HELLO that it has made itself.
	key := newKey()
	fake, _, err := Answer(key.Public(), NewHello(key, 7, 0).Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := hello.Finish(fake); err == nil {
		t.Error("tunnel-mac accepted a HELLO_OK that was made with another key")
	}
	if bytes.Equal(key.Public().filter(), newKey().Public().filter()) {
		t.Error("strangers can calculate the filter without the public key")
	}
}

// The public key alone is not enough. Somebody who knows it gets an answer, but cannot calculate the keys
// of the session from it.
func TestOnlyPublicKey(t *testing.T) {
	mac, other := newKey(), newKey()
	header := packet.Header{Kind: packet.Hello, Session: 7}.Encode()
	state := newHandshake(mac.Public(), &other, header)
	hello, _, _, err := state.WriteMessage(header, make([]byte, 8))
	if err != nil {
		t.Fatal(err)
	}
	helloOK, _, err := Answer(mac.Public(), hello, unknown)
	if err != nil {
		t.Fatalf("there was no answer, so this test shows nothing: %v", err)
	}
	if _, _, err := (&Hello{Session: 7, state: state}).Finish(helloOK); err == nil {
		t.Error("calculated the keys of the session without the secret key of the Mac")
	}
}

// flip returns a copy of b with one bit that is different.
func flip(b []byte, bit int) []byte {
	b = bytes.Clone(b)
	b[bit/8] ^= 1 << (bit % 8)
	return b
}

// changed calls try with copies of b. In each of them, one bit is different or the end is missing.
func changed(b []byte, try func(b []byte)) {
	for bit := range len(b) * 8 {
		try(flip(b, bit))
	}
	for size := range len(b) {
		try(b[:size])
	}
}

// If a single bit was changed on the way, or the end is missing, the packet must be refused.
func TestChanged(t *testing.T) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	changed(hello.Packet, func(b []byte) {
		if _, _, err := Answer(key.Public(), b, unknown); err == nil {
			t.Errorf("accepted a changed HELLO: %x", b)
		}
	})

	mac, server := start(t)
	_, b := mac.Seal([]byte("ls"))
	changed(b, func(b []byte) {
		if _, _, err := server.Open(b); err == nil {
			t.Errorf("accepted a changed packet: %x", b)
		}
	})
	if _, _, err := server.Open(b); err != nil {
		t.Errorf("the right packet was refused after the changed ones: %v", err)
	}
}

// The same goes for the HELLO_OK. A Hello can only be used once, so this needs a new one for every bit.
func TestChangedAnswer(t *testing.T) {
	key := newKey()
	answer := func() (*Hello, []byte) {
		hello := NewHello(key, 7, 0)
		helloOK, _, err := Answer(key.Public(), hello.Packet, unknown)
		if err != nil {
			t.Fatal(err)
		}
		return hello, helloOK
	}
	hello, helloOK := answer()
	if _, _, err := hello.Finish(helloOK); err != nil {
		t.Fatal(err)
	}
	for bit := range len(helloOK) * 8 {
		hello, helloOK := answer()
		b := flip(helloOK, bit)
		if h, err := packet.DecodeHeader(b); err != nil || h.Kind != packet.HelloOK || h.Session != hello.Session {
			continue // tunnel-mac looks at the header first
		}
		if _, _, err := hello.Finish(b); err == nil {
			t.Errorf("accepted a HELLO_OK with bit %d changed", bit)
		}
	}
}

// A packet that arrives twice must be refused the second time. The same goes for a packet that is sent
// back to where it came from.
func TestTwice(t *testing.T) {
	mac, server := start(t)
	_, first := mac.Seal([]byte("1"))
	_, second := mac.Seal([]byte("2"))
	for _, b := range [][]byte{second, first} { // the wrong order is fine
		if _, _, err := server.Open(b); err != nil {
			t.Error(err)
		}
	}
	for _, b := range [][]byte{first, second} {
		if _, _, err := server.Open(b); err == nil {
			t.Error("accepted a packet twice")
		}
		if _, _, err := mac.Open(b); err == nil {
			t.Error("tunnel-mac accepted its own packet")
		}
	}
}

// A HELLO that was recorded can be sent again, but the keys are different every time.
func TestRecordedHello(t *testing.T) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	helloOK, _, err := Answer(key.Public(), hello.Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	mac, _, err := hello.Finish(helloOK)
	if err != nil {
		t.Fatal(err)
	}
	_, recorded := mac.Seal([]byte("ls"))

	_, again, err := Answer(key.Public(), hello.Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := again.Open(recorded); err == nil {
		t.Error("a recorded session was accepted again")
	}
}

// seen must say the same as a simple list of all numbers.
func TestSeen(t *testing.T) {
	var s seen
	all := map[uint64]bool{}
	highest, accepted := uint64(0), 0
	for range 300_000 {
		var number uint64
		switch n := mathrand.IntN(1000); {
		case n < 1:
			number = highest + uint64(mathrand.IntN(3*memory)) // a large jump
		case n < 500:
			number = highest + uint64(mathrand.IntN(4))
		default:
			number = highest - min(highest, uint64(mathrand.IntN(memory+100)))
		}
		highest = max(highest, number)
		want := !all[number] && number+memory > highest
		if got := s.add(number); got != want {
			t.Fatalf("number %d, highest %d: got %v, want %v", number, highest, got, want)
		}
		all[number] = true
		if want {
			accepted++
		}
	}
	count := 0
	for _, word := range s.bits {
		count += bits.OnesCount64(word)
	}
	t.Logf("%d accepted, %d of the last %d are noted, highest %d", accepted, count, memory, highest)
}

// keygen on the Mac and register on the home server must fit together.
func TestKeyFiles(t *testing.T) {
	mac, server := filepath.Join(t.TempDir(), "new", "mac"), filepath.Join(t.TempDir(), "new", "server")
	if _, err := LoadSecretKey(mac); err == nil {
		t.Error("read a secret key before there was one")
	} else {
		t.Log(err)
	}
	if _, err := LoadPublicKey(server); err == nil {
		t.Error("read a public key before one was registered")
	} else {
		t.Log(err)
	}

	public, made, err := MakeKeys(mac)
	if err != nil || !made {
		t.Fatal(made, err)
	}
	if again, made, err := MakeKeys(mac); err != nil || made || again != public {
		t.Errorf("the second time: %v, %v, %v", again, made, err)
	}
	text, err := os.ReadFile(filepath.Join(mac, publicFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{newKey().Public().String(), string(text)} { // the last one replaces the first one
		if err := Register(server, text); err != nil {
			t.Fatal(err)
		}
	}

	secret, err := LoadSecretKey(mac)
	if err != nil {
		t.Fatal(err)
	}
	registered, err := LoadPublicKey(server)
	if err != nil {
		t.Fatal(err)
	}
	hello := NewHello(secret, 7, 0)
	helloOK, _, err := Answer(registered, hello.Packet, unknown)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := hello.Finish(helloOK); err != nil {
		t.Error(err)
	}
	if other, _, err := MakeKeys(t.TempDir()); err != nil || other == public {
		t.Errorf("two Macs have the same key (%v)", err)
	}
}

func TestLoad(t *testing.T) {
	key := newKey()
	text := base64.StdEncoding.EncodeToString(key[:])
	for _, test := range []struct {
		name, text     string
		mode           os.FileMode
		secret, public bool // is this fine for a secret key, and for a public key?
	}{
		{"good", text + "\n", 0o600, true, true},
		{"read only", text, 0o400, true, true},
		{"others can read it", text, 0o644, false, true},
		{"the group can change it", text, 0o620, false, false},
		{"others can change it", text, 0o602, false, false},
		{"empty", "", 0o600, false, false},
		{"short", text[:40], 0o600, false, false},
		{"long", base64.StdEncoding.EncodeToString(append(key[:], 0)), 0o600, false, false},
		{"two keys", text + "\n" + text, 0o600, false, false},
		{"words", "this is not a key, it is only text and not safe", 0o600, false, false},
	} {
		dir := t.TempDir()
		for _, name := range []string{secretFile, registeredFile} {
			path := filepath.Join(dir, name)
			if err := os.WriteFile(path, []byte(test.text), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(path, test.mode); err != nil {
				t.Fatal(err)
			}
		}
		secret, err := LoadSecretKey(dir)
		if (err == nil) != test.secret || test.secret && secret != key {
			t.Errorf("secret key, %s: %v", test.name, err)
		}
		t.Logf("secret key, %s: %v", test.name, err)
		public, err := LoadPublicKey(dir)
		if (err == nil) != test.public || test.public && public != PublicKey(key) {
			t.Errorf("public key, %s: %v", test.name, err)
		}
		t.Logf("public key, %s: %v", test.name, err)
	}
	for _, text := range []string{"", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAI", text + text} {
		if err := Register(t.TempDir(), text); err == nil {
			t.Errorf("registered %q", text)
		}
	}
}

// Strange data must not crash the program, and nobody can guess a packet that is accepted.
func FuzzReceived(f *testing.F) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	helloOK, server, err := Answer(key.Public(), hello.Packet, unknown)
	if err != nil {
		f.Fatal(err)
	}
	mac, _, err := hello.Finish(helloOK)
	if err != nil {
		f.Fatal(err)
	}
	other := newKey()
	f.Add([]byte{})
	f.Add(hello.Packet)
	f.Add(helloOK)
	for _, keys := range []*Keys{mac, server} {
		_, b := keys.Seal([]byte("ls"))
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		_, keys, err := Answer(other.Public(), b, unknown)
		if err == nil || keys != nil {
			t.Errorf("accepted %x as a HELLO", b)
		}
		if h, err := packet.DecodeHeader(b); err == nil && h.Kind == packet.HelloOK {
			if _, _, err := NewHello(other, 7, 0).Finish(b); err == nil {
				t.Errorf("accepted %x as a HELLO_OK", b)
			}
		}
		otherMac, _ := start(t)
		if _, _, err := otherMac.Open(b); err == nil {
			t.Errorf("accepted %x as a packet", b)
		}
	})
}

// The time that a stranger can cost: a HELLO that was made with another key.
func BenchmarkStranger(b *testing.B) {
	key, hello := newKey().Public(), NewHello(newKey(), 7, 0)
	for b.Loop() {
		Answer(key, hello.Packet, unknown)
	}
}

// The same for somebody who knows the public key of the Mac.
func BenchmarkAnswer(b *testing.B) {
	key := newKey()
	hello := NewHello(key, 7, 0)
	for b.Loop() {
		if _, _, err := Answer(key.Public(), hello.Packet, unknown); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkSeal(b *testing.B) {
	mac, _ := start(b)
	content := make([]byte, 9+packet.MaxData)
	b.SetBytes(packet.MaxData)
	for b.Loop() {
		mac.Seal(content)
	}
}

func BenchmarkOpen(b *testing.B) {
	mac, server := start(b)
	b.SetBytes(packet.MaxData)
	_, sealed := mac.Seal(make([]byte, 9+packet.MaxData))
	for b.Loop() {
		server.received = seen{}
		if _, _, err := server.Open(sealed); err != nil {
			b.Fatal(err)
		}
	}
}
