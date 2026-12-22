# Packet rules

This is what `tunnel-mac` and `tunnel-server` agree on when they talk over UDP. Both programs must follow it exactly.

Status: draft (2026-12-22), version 1

## An example first

`ssh` sends three pieces, and piece 1 gets lost.

```
tunnel-mac                             tunnel-server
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

There is a separate packet number because of encryption. AES-GCM is not safe if a number is used twice, so a piece that is sent again also gets a new number.

## Header (18 bytes)

All numbers are written with the largest digits first (big-endian).

| Position | Size | Content |
|---|---|---|
| 0 | 1 | Version (1 for now) |
| 1 | 1 | Type |
| 2 | 8 | Session number. `tunnel-mac` picks it at random when it starts |
| 10 | 8 | Packet number |
| 18 | the rest | Depends on the type |

A UDP packet is **never larger than 1,200 bytes**, and one piece of data has at most 1,150. With the header (18), the stream number and seq (8) and the check value that encryption will add (16), that is 1,192 bytes.

## Types

| Value | Name | Content | Meaning |
|---|---|---|---|
| 1 | HELLO | none | Asks to start a session |
| 2 | HELLO_OK | none | The session is accepted |
| 3 | NO_SESSION | none | This session number is not known |
| 4 | PING | value 8 | Are you there? |
| 5 | PONG | the same value 8 | Answer to PING |
| 6 | BYE | none | `tunnel-mac` stops, so end the session |
| 10 | OPEN | stream 4, seq 4 | New stream. seq is always 0 |
| 11 | DATA | stream 4, seq 4, data | A piece of data |
| 12 | FIN | stream 4, seq 4 | No more data in this direction |
| 13 | ACK | stream 4, next needed 4, limit 4, count 2, list of received seqs | Received |
| 14 | RESET | stream 4, reason 1 | Ends the stream right away |
| 15 | ACK_ASK | stream 4 | Send me an ACK with the current state |

## Sessions

1. `tunnel-mac` sends HELLO every 0.5 seconds until it gets HELLO_OK.
2. `tunnel-server` tells sessions apart by their number. If the IP or port of the Mac changes, it is still the same session. `tunnel-server` always answers to the address that the packet with the highest packet number came from.
3. After a restart `tunnel-server` does not know the old sessions. It answers with NO_SESSION, and `tunnel-mac` closes all connections and makes a new session.
4. `tunnel-mac` sends PING every 25 seconds, and also before it opens a stream. Without a PONG it sends the PING again every 0.5 seconds. This keeps the way through the router open, and it shows that `tunnel-server` is there and still knows the session.
5. If there is no PONG for 5 seconds, `tunnel-mac` closes a new `ssh` instead of letting it wait. Streams that are already open stay open, and go on when `tunnel-server` answers again.
6. When `tunnel-mac` is stopped, it sends BYE and `tunnel-server` ends the session. There is no answer to BYE, so it is sent three times.
7. If nothing arrives for 24 hours, `tunnel-server` ends the session. It is this long so that SSH is still there after the lid of the Mac was closed for a night.

## Rules for sending

1. OPEN, DATA and FIN share one row of seqs. So all three arrive in order and are sent again if lost.
2. Keep a piece until there is an ACK for it.
3. If the ACK does not come in time, send the piece again. The time starts at 1 second and follows the measured round trip time. It is at least 0.2 seconds.
4. If the same piece must be sent again, double the waiting time, up to 3 seconds.
5. Only measure the round trip time with pieces that were sent once.
6. Do not send a seq at or above the limit in the ACKs of the other side. Before the first ACK the limit is 2,048.
7. If the limit stops everything and no piece is waiting for an ACK, send ACK_ASK every 0.5 seconds.
8. On a quiet stream, send ACK_ASK every minute. A RESET is not sent again, so it can get lost. If the other side has ended the stream, this brings another RESET.
9. If too much is waiting to be sent, stop reading from TCP. This keeps the memory from growing.

The number of pieces that can be on their way without an ACK depends on the step.

| Step | How |
|---|---|
| 2 | One at a time |
| 4 | Starts with 10 and grows with every ACK. Halved when a piece is lost. Shared by all streams |

From step 4, a piece is sent again early when 3 later ones have arrived before it.

## Rules for receiving

1. If it is the seq needed next, pass it to TCP, and then the kept ones that follow it.
2. If it is a later seq, only keep it.
3. If it arrived before, drop it but send the ACK again. The last ACK may have been lost.
4. If it is at or above the limit, drop it.
5. Answer OPEN, DATA and FIN with an ACK. The list of received seqs only has those that arrived early, smallest first, at most 64.
6. The limit is the seq needed next plus the free slots. A stream has 2,048 slots. A limit that was sent is never lowered.
7. When at least half of the slots have become free again, send an ACK with the new limit.

## Closing a stream

- When TCP ends on one side, send FIN in that direction. The other direction still works.
- The stream ends when both FINs have an ACK. Remember it for 30 seconds to answer late packets, then forget it.
- If connecting to `sshd` fails or TCP has an error, send RESET.
- Answer packets for a stream that has ended with RESET. But never answer a RESET with a RESET.
- Ignore packets for an unknown stream unless they are OPEN. The OPEN may be lost or late.
- A stream number is used only once in a session. If OPEN arrives again for a stream that has ended, do not connect again.

Reasons for RESET: 1 = could not connect to `sshd`, 2 = TCP error, 3 = the stream has already ended

## What is tested

`go test ./...` checks the following. All of it runs on one computer, not over the real internet. Speed control comes in step 4, so it is not tested yet.

- `rules_test.go`: tests only the rules for resending, ACKs and limits, with a fake clock. Up to 40% of the packets are lost, the order is mixed up and some arrive twice, and still the same data must arrive.
- `tunnel_test.go`: tests the code of both programs over real UDP. It covers a bad network, a lost RESET, an OPEN that arrives several times, a restart of `tunnel-server`, a home server that does not answer, and a Mac that sleeps, changes its address or stops.

## Still open

- In step 5, HELLO and HELLO_OK become an exchange of encryption keys. Until then anyone on the home network can send NO_SESSION or BYE, or move a session to another address. From step 5 on, only believe packets that were encrypted with the right key.
