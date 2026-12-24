# Packet rules

This is what `tunnel-client` and `tunnel-server` agree on when they talk. Both programs must follow it exactly. The packets go over UDP or through the Worker, and they are the same on both ways.

Status: draft (2026-12-24), version 4. A program ignores packets with another version, so update both programs together.

## An example first

`ssh` sends three pieces, and piece 1 gets lost.

```
tunnel-client                          tunnel-server
  OPEN  stream 1, seq 0  ─────────▶   connects to sshd
  DATA  stream 1, seq 1  ───✕         (lost)
  DATA  stream 1, seq 2  ─────────▶   1 is missing, so 2 is only kept
        ◀─────────  ACK  next needed 1, received [2]
  DATA  stream 1, seq 1  ─────────▶   passes 1 and 2 to sshd in order
        ◀─────────  ACK  next needed 3
```

## Three kinds of numbers

| Number | Meaning | When sent again |
|---|---|---|
| Stream number | One for each TCP connection. With `ssh` and `scp` at the same time, 1 and 2 | stays the same |
| seq | Order of the pieces in one stream. Each direction starts from 0 | stays the same |
| Packet number | Goes up by 1 with every UDP packet | **new number** |

There is a separate packet number because of the [encryption](04-security.md). It is only safe if a number is never used twice, so a piece that is sent again also gets a new number.

## Header (18 bytes)

All numbers are written with the largest digits first (big-endian).

| Position | Size | Content |
|---|---|---|
| 0 | 1 | Version (4 for now) |
| 1 | 1 | Kind |
| 2 | 8 | Session number. `tunnel-client` picks a new one at random for every session |
| 10 | 8 | Packet number. 0 in HELLO and HELLO_OK |

The header is not encrypted, but nobody can change it. What follows depends on the kind:

| Kind | Name | After the header | Meaning |
|---|---|---|---|
| 1 | HELLO | public key 32, **old session 8**, check value 16 | Asks for a new session. The old session is the one until now, or 0 |
| 2 | HELLO_OK | public key 32, **known 1**, check value 16 | The session is accepted. Known is 1 if `tunnel-server` still knows the old session |
| 3 | | **type 1, content**, check value 16 | All other packets |

The bold parts are encrypted.

A UDP packet is **never larger than 1,200 bytes**, and one piece of data has at most 1,150. With the header (18), the type (1), the stream number and seq (8) and the check value (16), that is 1,193 bytes.

## Types

| Value | Name | Content | Meaning |
|---|---|---|---|
| 1 | PING | value 8 | Are you there? |
| 2 | PONG | the same value 8 | Answer to PING |
| 3 | BYE | none | `tunnel-client` stops, so end the session |
| 4 | ADDRESSES | up to 8 times: IP 4, port 2 | The sender may be reached here directly |
| 10 | OPEN | stream 4, seq 4 | New stream. seq is always 0 |
| 11 | DATA | stream 4, seq 4, data | A piece of data |
| 12 | FIN | stream 4, seq 4 | No more data in this direction |
| 13 | ACK | stream 4, next needed 4, limit 4, newest 8, count 2, rows | Received |
| 14 | RESET | stream 4, reason 1 | Ends the stream right away |
| 15 | ACK_ASK | stream 4 | Send me an ACK with the current state |

In an ACK, "newest" is the highest packet number that has arrived in this stream. The rows are the seqs that arrived although an earlier one is missing. Each row has the first seq (4) and the seq after the last one (4). So 5, 6, 7 and 9 are two rows: 5–8 and 9–10.

## Sessions

1. `tunnel-client` sends HELLO every 0.5 seconds until it gets HELLO_OK. Then it sends a PING, and the session starts when this arrives. If it does not arrive for 10 seconds, `tunnel-server` forgets the session.
2. `tunnel-server` tells sessions apart by their number. If the address of the client changes, or if it takes another way, it is still the same session. `tunnel-server` always sends to where the packet with the highest packet number came from. Only a PONG goes back to where its PING came from, because it shows if this way works. This is how `tunnel-client` finds a direct way (see [Finding each other](05-addresses.md)).
3. `tunnel-client` sends PING every 25 seconds, before it opens a stream, and when an ACK does not come. Without a PONG it sends the PING again every 0.5 seconds. This keeps the way through the router open, and it shows that `tunnel-server` is there and still knows the session.
4. After a restart `tunnel-server` does not know the old sessions, and it ignores their packets. So if there is no PONG for a second, `tunnel-client` also sends a HELLO. If HELLO_OK says that the old session is not known any more, `tunnel-client` closes its connections and uses the new one. Otherwise the old one goes on.
5. If there is no PONG for 5 seconds, `tunnel-client` closes a new `ssh` instead of letting it wait. Streams that are already open stay open, and go on when `tunnel-server` answers again.
6. When `tunnel-client` is stopped, it sends BYE and `tunnel-server` ends the session. There is no answer to BYE, so it is sent three times.
7. If nothing arrives for 24 hours, `tunnel-server` ends the session. It is this long so that SSH is still there after the lid of the client was closed for a night.

## Rules for sending

1. OPEN, DATA and FIN share one row of seqs. So all three arrive in order and are sent again if lost.
2. Keep a piece until there is an ACK for it.
3. A piece is lost when it has not arrived, but a packet that was sent at least 3 packets later has. Lost pieces are sent before new ones. If a lost piece arrives after all, the network only mixed up the order. Then double the 3, up to 256.
4. If there is no ACK for too long, send the oldest piece again. "Too long" is 1 second at first and then follows the round trip time. It is at least 0.05 seconds. If there is still no ACK, double it, up to 1 second.
5. The round trip time is the time from right before sending the packet that the ACK calls "newest" until getting the ACK.
6. Do not send a seq at or above the limit in the ACKs of the other side. Before the first ACK the limit is 2,048.
7. If the limit stops everything and no piece is waiting for an ACK, send ACK_ASK every 0.5 seconds.
8. On a quiet stream, send ACK_ASK every minute. A RESET is not sent again, so it can get lost. If the other side has ended the stream, this brings another RESET.
9. If pieces are still waiting to be sent, stop reading from TCP. This keeps the memory from growing.

## How much may be on its way

The window is the number of pieces that may be on their way without an ACK. All streams of a session share it. If it is too small, the network is idle most of the time. If it is too large, the pieces wait in a queue in front of the slowest place, and a letter typed in `ssh` has to wait there too.

The round trip time shows how long this queue is. The lowest time so far is the time without a queue, and everything above it is waiting. A change of the window can only be seen a round trip later. So wait for one round trip, watch the next one, and then decide:

| What was seen | What to do with the window |
|---|---|
| At the start, and there is almost no queue | Double it |
| A queue of less than 15 ms | Make it larger, by a quarter at most |
| 15 to 22 ms | Keep it |
| More than 22 ms | Try half of it |
| Half did not make the queue shorter | Go back to the old size. The queue is not ours, or the way got longer. From now on this time counts as the lowest one |
| More than 2% of the pieces got lost | The queue was full. Make the window smaller, and only allow half of that queue instead of 15 ms |

- It starts with 10 pieces, and it is always between 4 and 2,048.
- If there was no ACK for a second, or if the packets take another way, start again with 10.
- A stream with nothing on its way may always send one piece. So typing never waits for a file. If several streams wait, they take turns.

Most TCP connections do not look at the queue. They get faster until something is lost. That is why the tunnel is much faster when a few packets get lost for other reasons, and why typing stays quick. But next to a large download by somebody else, the tunnel steps back and only gets a small part.

## Rules for receiving

1. If it is the seq needed next, pass it to TCP, and then the kept ones that follow it.
2. If it is a later seq, only keep it.
3. If it arrived before, drop it but send the ACK again. The last ACK may have been lost.
4. If it is at or above the limit, drop it.
5. Answer OPEN, DATA and FIN with an ACK. If several are waiting, one ACK is enough for all of them. It has at most 100 rows, smallest seq first. If there are 100, more seqs may have arrived after the last row.
6. The limit is the seq needed next plus the free slots. A stream has 2,048 slots. A limit that was sent is never lowered.
7. When at least half of the slots have become free again, send an ACK with the new limit.
8. The system keeps packets in a buffer until the program reads them. Wi-Fi hands over up to a few hundred packets at the same moment, and what does not fit is lost. So ask for a buffer of 4 MB. Linux only gives it if `net.core.rmem_max` allows it (see the [README](../README.md)).

## Closing a stream

- When TCP ends on one side, send FIN in that direction. The other direction still works.
- The stream ends when both FINs have an ACK. Remember it for 30 seconds to answer late packets, then forget it.
- If connecting to `sshd` fails or TCP has an error, send RESET.
- Answer packets for a stream that has ended with RESET. But never answer a RESET with a RESET.
- Ignore packets for an unknown stream unless they are OPEN. The OPEN may be lost or late.
- A stream number is used only once in a session. If OPEN arrives again for a stream that has ended, do not connect again.

Reasons for RESET: 1 = could not connect to `sshd`, 2 = TCP error, 3 = the stream has already ended

## What is tested

`go test ./...` checks the following. All of it runs on one computer, not over the real internet.

- `secure_test.go`: the encryption alone. Another key, the public key alone, a changed bit or a packet that arrives twice must be refused.
- `security_test.go`: both programs against strangers, recorded packets and fake answers. It also covers the start of a session with lost packets, and a restart of `tunnel-server` while `ssh` is open.
- `rules_test.go`: the rules for resending, ACKs and limits, with a fake clock. Up to 40% of the packets are lost, the order is mixed up and some arrive twice, and still the same data must arrive.
- `speed_test.go`: the window, with a fake clock and six different networks. A file must use most of the network, and typing must stay quick. It also moves the client to another network in the middle of a file.
- `stun_test.go`: reading the answer of a STUN server.
- `worker_test.go`: both programs with a pretend Worker. They must find the direct way, and work without one. The direct way and the connection to the Worker break while `ssh` is open.
- `tunnel_test.go`: the code of both programs over real UDP. It covers a bad network, a lost RESET, an OPEN that arrives several times, a restart of `tunnel-server`, a home server that does not answer, and a client that sleeps, changes its address or stops.
