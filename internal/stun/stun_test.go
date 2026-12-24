package stun

import (
	"encoding/hex"
	"net/netip"
	"strings"
	"testing"
)

// The example from RFC 5769, section 2.2. The outside address in it is 192.0.2.1:32853.
var example, _ = hex.DecodeString(strings.ReplaceAll("0101003c 2112a442 b7e7a701 bc34d686 fa87dfae"+
	"8022000b 74657374 20766563 746f7220"+
	"00200008 0001a147 e112a643"+
	"00080014 2b91f599 fd9e90c3 8c7489f9 2af9ba53 f06be7d7"+
	"80280004 c07d4c96", " ", ""))

var exampleID = ID(example[8:20])

func TestParse(t *testing.T) {
	want := netip.MustParseAddrPort("192.0.2.1:32853")
	if got, err := Parse(example, exampleID); got != want || err != nil {
		t.Errorf("got %v (%v), want %v", got, err, want)
	}

	change := func(at int, to byte) []byte {
		b := append([]byte(nil), example...)
		b[at] = to
		return b
	}
	for name, b := range map[string][]byte{
		"empty":             nil,
		"only the header":   example[:20],
		"cut off":           example[:len(example)-1],
		"a question":        change(0, 0),
		"another cookie":    change(4, 0),
		"another number":    change(8, 0),
		"a field too long":  change(23, 200),
		"no address (IPv6)": change(41, 2),
	} {
		if got, err := Parse(b, exampleID); err == nil {
			t.Errorf("%s: accepted, address %v", name, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(example)
	f.Fuzz(func(t *testing.T, b []byte) {
		if outside, err := Parse(b, exampleID); (err == nil) != outside.IsValid() {
			t.Errorf("address %v, but error %v", outside, err)
		}
	})
}
