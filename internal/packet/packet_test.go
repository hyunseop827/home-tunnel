package packet

import (
	"bytes"
	"net/netip"
	"reflect"
	"testing"
)

// Reading a packet that was just made must give the same packet.
func TestRoundTrip(t *testing.T) {
	var manyRows []Row
	for i := range uint32(MaxGot) {
		manyRows = append(manyRows, Row{5 + 2*i, 6 + 2*i})
	}
	packets := []Packet{
		{Type: Ping, Value: 1<<64 - 1},
		{Type: Pong, Value: 5},
		{Type: Bye},
		{Type: Addresses},
		{Type: Addresses, Addresses: []netip.AddrPort{netip.MustParseAddrPort("192.168.0.10:9000"), netip.MustParseAddrPort("203.0.113.5:65535")}},
		{Type: Open, Stream: 1},
		{Type: Data, Stream: 1, Seq: 1, Data: []byte("ls\n")},
		{Type: Data, Stream: 1, Seq: 2, Data: bytes.Repeat([]byte{9}, MaxData)},
		{Type: Fin, Stream: 1, Seq: 3},
		{Type: Reset, Stream: 1, Reason: ReasonDialFailed},
		{Type: Ack, Stream: 1, Next: 4, Limit: 2052, Newest: 6},
		{Type: Ack, Stream: 1, Next: 4, Limit: 2052, Newest: 6, Got: []Row{{5, 6}, {7, 9}}},
		{Type: Ack, Stream: 1, Next: 4, Limit: 2052, Newest: 6, Got: manyRows},
		{Type: AckAsk, Stream: 1},
	}
	for _, want := range packets {
		got, err := Decode(want.Encode())
		if err != nil {
			t.Fatalf("type %d: %v", want.Type, err)
		}
		if !reflect.DeepEqual(*got, want) {
			t.Errorf("type %d: got %+v, sent %+v", want.Type, *got, want)
		}
	}

	for _, want := range []Header{{Hello, 7, 0}, {HelloOK, 7, 0}, {Encrypted, 1<<64 - 1, 1}} {
		if got, err := DecodeHeader(want.Encode()); err != nil || got != want {
			t.Errorf("got %+v (%v), sent %+v", got, err, want)
		}
	}
}

// A header that does not follow the rules must be refused.
func TestWrongHeader(t *testing.T) {
	good := Header{Kind: Encrypted, Session: 7, Number: 1}.Encode()
	version := bytes.Clone(good)
	version[0]--
	for what, b := range map[string][]byte{
		"nothing":           {},
		"too short":         good[:HeaderSize-1],
		"too long":          append(bytes.Clone(good), make([]byte, MaxSize)...),
		"other version":     version,
		"kind 0":            Header{Kind: 0}.Encode(),
		"kind 4":            Header{Kind: 4}.Encode(),
		"HELLO with number": Header{Kind: Hello, Number: 1}.Encode(),
		"HELLO_OK with one": Header{Kind: HelloOK, Number: 1}.Encode(),
	} {
		if h, err := DecodeHeader(b); err == nil {
			t.Errorf("%s: got %+v", what, h)
		}
	}
}

// The bytes must be at the positions written in the document.
func TestLayout(t *testing.T) {
	want := []byte{
		4, 3, // version, kind
		1, 2, 3, 4, 5, 6, 7, 8, // session number
		0, 0, 0, 0, 0, 0, 0, 9, // packet number
	}
	if got := (Header{Kind: Encrypted, Session: 0x0102030405060708, Number: 9}).Encode(); !bytes.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	p := Packet{Type: Data, Stream: 1, Seq: 2, Data: []byte("ls")}
	want = []byte{
		11,         // type
		0, 0, 0, 1, // stream number
		0, 0, 0, 2, // seq
		'l', 's',
	}
	if got := p.Encode(); !bytes.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}

	p = Packet{Type: Ack, Stream: 1, Next: 4, Limit: 2052, Newest: 9, Got: []Row{{5, 6}, {7, 9}}}
	want = []byte{
		13,         // type
		0, 0, 0, 1, // stream number
		0, 0, 0, 4, // seq needed next
		0, 0, 8, 4, // limit (2052)
		0, 0, 0, 0, 0, 0, 0, 9, // newest packet number
		0, 2, // count
		0, 0, 0, 5, 0, 0, 0, 6, // 5 arrived early
		0, 0, 0, 7, 0, 0, 0, 9, // 7 and 8 too
	}
	if got := p.Encode(); !bytes.Equal(got, want) {
		t.Errorf("got  %v\nwant %v", got, want)
	}
}

// Strange data must not crash the program.
func FuzzDecode(f *testing.F) {
	f.Add([]byte{})
	f.Add((&Packet{Type: Data, Data: []byte("x")}).Encode())
	f.Add((&Packet{Type: Reset}).Encode())
	f.Add((&Packet{Type: Ack, Got: []Row{{5, 6}, {7, 9}}}).Encode())
	f.Add((&Packet{Type: AckAsk}).Encode())
	f.Add((&Packet{Type: Ping, Value: 5}).Encode())
	f.Add((&Packet{Type: Addresses, Addresses: []netip.AddrPort{netip.MustParseAddrPort("10.0.0.1:1")}}).Encode())
	f.Fuzz(func(t *testing.T, b []byte) {
		p, err := Decode(b)
		if err == nil && !bytes.Equal(p.Encode(), b) {
			t.Errorf("the packet is different when made again: %v", b)
		}
	})
}
