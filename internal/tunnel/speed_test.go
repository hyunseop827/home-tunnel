package tunnel

import (
	"slices"
	"testing"
	"time"
)

// A large file must be fast, and typing in ssh must stay quick at the same time.
func TestSpeed(t *testing.T) {
	const ms = time.Millisecond
	for _, c := range []struct {
		name      string
		net       fakeNetwork
		megabytes int
		share     float64       // the file must use at least this much of the network
		typing    time.Duration // most letters must arrive this fast
	}{
		{"home Wi-Fi", fakeNetwork{rate: 20e6, delay: 2 * ms, queue: 100 * ms}, 100, 0.9, 20 * ms},
		{"cafe", fakeNetwork{rate: 12e6, delay: 15 * ms, queue: 100 * ms, loss: 0.01}, 100, 0.85, 35 * ms},
		{"wrong order", fakeNetwork{rate: 6e6, delay: 15 * ms, queue: 100 * ms, loss: 0.01, mix: 20 * ms}, 50, 0.8, 55 * ms},
		{"slow with a long queue", fakeNetwork{rate: 1e6, delay: 20 * ms, queue: 2000 * ms}, 20, 0.9, 40 * ms},
		{"slow with a short queue", fakeNetwork{rate: 1e6, delay: 20 * ms, queue: 5 * ms}, 20, 0.83, 80 * ms}, // some letters get lost
		{"other side of the world", fakeNetwork{rate: 6e6, delay: 100 * ms, queue: 100 * ms}, 100, 0.75, 130 * ms},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			n := &c.net
			n.start(1)
			typing := typeLetters(n)
			file := n.newStream(slots)
			file[0].toSend = make([]byte, c.megabytes*1e6)
			took := n.run(time.Hour, func() bool { return file[1].in.ended })

			speed := float64(len(file[1].got)) / took.Seconds()
			slices.Sort(*typing)
			letter := (*typing)[len(*typing)*9/10]
			t.Logf("%.1f of %.1f MB/s, typing %v, %d of %d pieces sent again", speed/1e6, n.rate/1e6, letter.Round(ms/10), file[0].out.resent, file[0].out.next)
			if speed < c.share*n.rate {
				t.Errorf("the file only had %.0f%% of the network, want %.0f%%", speed/n.rate*100, c.share*100)
			}
			if letter > c.typing {
				t.Errorf("typing took %v, want %v", letter, c.typing)
			}
			if again := float64(file[0].out.resent) / float64(file[0].out.next); again > n.loss+0.03 {
				t.Errorf("%.0f%% of the pieces were sent again", again*100)
			}
		})
	}
}

// typeLetters types a letter every 100ms and collects how long each one took to arrive.
func typeLetters(n *fakeNetwork) *[]time.Duration {
	ssh := n.newStream(slots)
	ssh[0].typing, ssh[1].typing = true, true
	var times []time.Duration
	var typeOne func()
	typeOne = func() {
		sent, before := n.now, len(ssh[1].got)
		ssh[0].toSend, ssh[0].ready = []byte("x"), true
		var look func()
		look = func() {
			if len(ssh[1].got) > before {
				times = append(times, n.now.Sub(sent))
				n.after(100*time.Millisecond, typeOne)
				return
			}
			n.after(time.Millisecond/2, look)
		}
		look()
	}
	n.after(0, typeOne)
	return &times
}

// The client is closed at home and opened in a cafe, or the way gets longer in the middle of a file. The
// window must find the right size again.
func TestOtherNetwork(t *testing.T) {
	const ms = time.Millisecond
	for name, silence := range map[string]time.Duration{"closed for a minute": time.Minute, "right away": 0} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			n := &fakeNetwork{rate: 40e6, delay: ms, queue: 100 * ms}
			n.start(1)
			file := n.newStream(slots)
			file[0].toSend = make([]byte, 400e6)
			n.run(3*time.Second, func() bool { return false })

			n.loss = 1
			n.run(silence, func() bool { return false })
			n.rate, n.delay, n.loss, n.longest = 5e6, 30*ms, 0, 0
			n.run(5*time.Second, func() bool { return false }) // the time to find the right size
			if silence > 0 && n.longest > 50*ms {
				t.Errorf("it started with too much, the queue was %v long", n.longest)
			}

			before := len(file[1].got)
			n.run(5*time.Second, func() bool { return false })
			speed := float64(len(file[1].got)-before) / 5
			queue := n.free[0].Sub(n.now)
			t.Logf("%.1f of 5 MB/s, the queue is %v long", speed/1e6, queue.Round(ms/10))
			if speed < 0.85*5e6 || queue > 50*ms {
				t.Errorf("the window did not find the right size")
			}
		})
	}
}
