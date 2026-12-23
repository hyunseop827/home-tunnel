// Package secure makes sure that only the Mac and the home server can talk to each other. It checks who
// sent a packet, and it encrypts everything after the header. The rules are in docs/04-security.md.
//
//	key.go     the keys of the Mac
//	secure.go  starts a session and encrypts its packets
//	seen.go    throws away packets that arrive twice
package secure

import (
	"encoding/binary"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/flynn/noise"

	"tunnel/internal/packet"
)

// TagSize is the size of the check value at the end of every packet.
const TagSize = 16

var suite = noise.NewCipherSuite(noise.DH25519, noise.CipherChaChaPoly, noise.HashSHA256)

// newHandshake prepares the handshake KNpsk0 of the Noise Protocol Framework. secret is nil in
// tunnel-server. The header of the HELLO is a part of all check values.
func newHandshake(public PublicKey, secret *SecretKey, header []byte) *noise.HandshakeState {
	config := noise.Config{
		CipherSuite:           suite,
		Pattern:               noise.HandshakeKN,
		Prologue:              header,
		PresharedKey:          public.filter(),
		PresharedKeyPlacement: 0,
	}
	if secret != nil {
		config.Initiator = true
		config.StaticKeypair = noise.DHKey{Private: secret[:], Public: public[:]}
	} else {
		config.PeerStatic = public[:]
	}
	state, err := noise.NewHandshakeState(config)
	if err != nil {
		panic(err) // this cannot happen, because nothing here depends on what was received
	}
	return state
}

// Hello is a HELLO that was not answered yet. Only tunnel-mac makes one.
type Hello struct {
	Session uint64 // the number of the new session
	Packet  []byte // the whole UDP packet. It can be sent more than once
	state   *noise.HandshakeState
}

// NewHello asks for a new session. old is the number of the session until now, or 0 if there is none.
func NewHello(secret SecretKey, session, old uint64) *Hello {
	header := packet.Header{Kind: packet.Hello, Session: session}.Encode()
	state := newHandshake(secret.Public(), &secret, header)
	b, _, _, err := state.WriteMessage(header, binary.BigEndian.AppendUint64(nil, old))
	if err != nil {
		panic(err) // the system has no random numbers, so nothing would be safe
	}
	return &Hello{Session: session, Packet: b, state: state}
}

// Finish reads the HELLO_OK and returns the keys of the new session. known tells if tunnel-server still
// knows the old session. After an error the Hello cannot be used any more.
func (h *Hello) Finish(b []byte) (keys *Keys, known bool, err error) {
	content, toServer, toMac, err := h.state.ReadMessage(nil, b[packet.HeaderSize:])
	if err != nil {
		return nil, false, err
	}
	if len(content) != 1 {
		return nil, false, packet.ErrInvalid
	}
	return newKeys(h.Session, toServer, toMac), content[0] == 1, nil
}

// Answer checks a HELLO and makes the HELLO_OK for it. It asks known if there still is the old session.
// Only tunnel-server uses it. The other side may only know the public key. Only the Mac can calculate
// the keys from the HELLO_OK, so the first packet that Open accepts proves that it is the Mac.
func Answer(mac PublicKey, b []byte, known func(old uint64) bool) (helloOK []byte, keys *Keys, err error) {
	header, err := packet.DecodeHeader(b)
	if err != nil {
		return nil, nil, err
	}
	state := newHandshake(mac, nil, b[:packet.HeaderSize])
	content, _, _, err := state.ReadMessage(nil, b[packet.HeaderSize:]) // this checks the check value first
	if err != nil {
		return nil, nil, err
	}
	if len(content) != 8 {
		return nil, nil, packet.ErrInvalid
	}
	reply := []byte{0}
	if known(binary.BigEndian.Uint64(content)) {
		reply[0] = 1
	}
	header.Kind = packet.HelloOK
	helloOK, toServer, toMac, err := state.WriteMessage(header.Encode(), reply)
	if err != nil {
		return nil, nil, err
	}
	return helloOK, newKeys(header.Session, toMac, toServer), nil
}

// Keys are the secret keys of one session, one for each direction. They are only in memory.
type Keys struct {
	session  uint64
	out, in  noise.Cipher
	sent     atomic.Uint64 // the last packet number that was used
	mu       sync.Mutex
	received seen
}

func newKeys(session uint64, out, in *noise.CipherState) *Keys {
	return &Keys{session: session, out: out.Cipher(), in: in.Cipher()}
}

// Session is the number of the session.
func (k *Keys) Session() uint64 { return k.session }

// Seal encrypts content and returns the whole UDP packet. It gives every packet a new number, because
// the encryption is only safe if a number is never used twice.
func (k *Keys) Seal(content []byte) (number uint64, b []byte) {
	number = k.sent.Add(1)
	header := packet.Header{Kind: packet.Encrypted, Session: k.session, Number: number}.Encode()
	return number, k.out.Encrypt(header, number, header, content)
}

var errTwice = errors.New("this packet arrived before, or it is too old")

// Open checks a UDP packet and returns what was encrypted. It accepts every packet number only once.
func (k *Keys) Open(b []byte) (number uint64, content []byte, err error) {
	header, err := packet.DecodeHeader(b)
	if err != nil {
		return 0, nil, err
	}
	content, err = k.in.Decrypt(nil, header.Number, b[:packet.HeaderSize], b[packet.HeaderSize:])
	if err != nil {
		return 0, nil, err
	}
	// Only look at the number now. Before this it could be from anybody.
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.received.add(header.Number) {
		return 0, nil, errTwice
	}
	return header.Number, content, nil
}
