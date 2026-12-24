# Finding each other

How the two programs find each other from anywhere, and how they get a direct way through the routers.

Status: draft (2026-12-24)

## The problem

- At home the home server is `192.168.0.10`, but nobody outside can use this address. The one that its router has on the internet can change.
- A router throws away packets from outside that nobody inside waits for. Both computers are behind a router, so none of them can send the first packet.

So they need a place that both can reach: the Worker. It is a small program at Cloudflare.

## The way to a direct connection

```
tunnel-client                  Worker                  tunnel-server
     │                           │ ◀── always connected ── │
     │ ── 1. HELLO, PING ──────▶ │ ──────────────────────▶ │
     │ ── 2. ADDRESSES ────────▶ │ ──────────────────────▶ │ 3. opens its router
     │ ◀──────────────────────── │ ◀─── 4. ADDRESSES ───── │
     │                                                     │
     │ ═══ 5. PING ══════════════════════════════════════▶ │
     │ ◀══════════════════════════════════════════ PONG ══ │ from now on directly
```

1. `tunnel-server` always keeps a WebSocket to the Worker open, and `tunnel-client` opens one when it starts. The Worker passes on every packet from one to the other. So the session starts there, and `ssh` could already use it.
2. `tunnel-client` sends the addresses where it may be reached. There are two: the inside one, which its computer has in its own Wi-Fi, and the outside one, which its router uses on the internet.
3. `tunnel-server` sends one small packet to each of them. This packet is not meant to arrive. But now the router at home waits for answers from there, so it lets them in.
4. `tunnel-server` sends its own two addresses.
5. `tunnel-client` sends a PING to each of them. With this, its own router waits for answers too. If a PONG comes back directly, this way works, and both use it for everything.

At home the inside address of the home server works, and from outside the outside one. This is called hole punching.

## The outside address

A computer cannot see its outside address. So it asks a STUN server on the internet: from which address does my packet come? The question must come from the same UDP socket as the packets of the tunnel, because a router uses another port for every socket.

## The packet that does not arrive

Every router on the way makes the TTL of a packet smaller by 1, and throws the packet away at 0. The packet of number 3 starts with 4. So it gets through the router at home, even if there are two or three in a row, but not to the other side.

If it did arrive, some routers there would remember it as a connection that somebody else has started. Then they would send the PING of `tunnel-client` from another port, and the router at home would not let it in.

## If there is no direct way

Then everything stays on the way through the Worker. It is slower, but it works wherever web pages work. `tunnel-client` looks for a direct way 6 times in the first 3 seconds, and after that every 30 seconds. There often is none if

- a network blocks UDP, or
- a router uses another port for every address that it sends to (symmetric NAT). Then the port from the STUN server is the wrong one. Many phone networks do this.

## If the way breaks

If there is no PONG for a second, `tunnel-client` sends the next PING both on the way until now and through the Worker, and uses the way that answers first. If the connection to the Worker is dead too, it opens a new one. Then it looks for a direct way again. So `ssh` goes on a few seconds after the Wi-Fi has changed.

## The Worker

The code is in [worker.js](../worker/worker.js). The two programs meet in a room. Its name is calculated from the public key of the client, so both know it, and a stranger cannot guess it.

The Worker sees the outside addresses of both computers, and when and how much they send. It cannot read the packets. The [security document](04-security.md) says what somebody could do with it.

It costs nothing, but there is a [daily limit](https://developers.cloudflare.com/durable-objects/platform/pricing/) of 100,000 requests. Opening a connection is one request, and so are 20 packets. This is enough for 1 to 2 GB a day through the Worker. A direct connection needs almost nothing of it. If the limit is reached, the Worker stops until 00:00 UTC (09:00 in Korea). Then no new connection is possible, but the direct ones go on.

## Decisions

| Decision | Reason |
|---|---|
| Meet at the Worker first, and look for a direct way after that | It always works right away. And the packets with the addresses are encrypted like all others |
| The Worker also relays the data | It passes on packets anyway. So there is no other server to run |
| WebSocket to the Worker | It works wherever web pages work |
| `tunnel-server` does not look for a direct way itself | Only the client moves. If only one side decides, they always agree |
| Only `stun.cloudflare.com` | Nobody besides Cloudflare gets to know the addresses |
| Only IPv4 for the direct way | Simple, and nearly every network has it |
