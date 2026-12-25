# Architecture

A program that connects a client to the home server with SSH from anywhere. File transfer, remote coding and running agents all happen on top of that connection.

The client is the computer that connects. For now it is a Mac, and later it may be a computer with Linux.

Status: draft (2026-12-24)

## How data flows

```
                         Worker
                      (at Cloudflare)
                     ╱               ╲
ssh ──TCP── tunnel-client ══UDP══ tunnel-server ──TCP── sshd
     (on the client)     (internet)    (on the home server)
```

1. `tunnel-client` and `tunnel-server` meet at the Worker and look for a direct way. How they do this is in [Finding each other](05-addresses.md).
2. `tunnel-client` starts `ssh`. It only speaks TCP, so it connects to `tunnel-client` on the same computer (`127.0.0.1:2222`). Files go through `ssh` too, with SFTP.
3. `tunnel-client` cuts the data into small pieces, numbers them, encrypts them and sends them over UDP.
4. `tunnel-server` decrypts the pieces and puts them in order. `tunnel-client` sends missing pieces again.
5. `tunnel-server` connects to `127.0.0.1:22` on the server with TCP and passes the data to `sshd`.
6. The answer takes the same way back.

If there is no direct way, the same packets go through the Worker.

## Three programs

| Program | Runs on | What it does |
|---|---|---|
| `tunnel-client` | Client | Takes local TCP and sends it over UDP |
| `tunnel-server` | Home server (always on) | Takes UDP and passes it to `sshd` |
| Worker | Cloudflare | Brings the two together. Relays the data if there is no direct way |

## Layers inside the programs

Both programs have the same layers. A layer only knows the one right below it.

| Layer | Job | Built in step |
|---|---|---|
| Streams | Give each TCP connection a number, open it and close it | 1 |
| Order and resending | Numbers, ACKs, sending again, speed | 2, 4 |
| Encryption | Check who is on the other side, encrypt | 5 |
| Path | Direct UDP, or a relay through the Worker | 6 |

Order and resending are above the path. So SSH stays connected when the Wi-Fi changes, or when a direct path turns into a relay.

## The home server (checked on 2026-12-22)

| Item | Value |
|---|---|
| Model, OS | TFX245S laptop, Debian 13 (no desktop) |
| CPU | Intel i5-10210U, x86_64, has AES |
| Memory | 16GB |
| Storage | 477GB SSD (427GB free) |
| Network | Wi-Fi for now (`wlo1`). There is also a LAN port (`enp3s0`) |

With a cable the IP may change. Then set `192.168.0.10` for the LAN port in the router.

## Folders

```
cmd/tunnel-client/  program for the client
cmd/tunnel-server/  program for the home server
internal/packet/    makes and reads packets (used by both programs)
internal/secure/    checks who sent a packet, encrypts it (used by both programs)
internal/stun/      asks for the outside address (used by both programs)
internal/tunnel/    streams, order, resending, ways (used by both programs)
internal/files/     sends and gets files (used by tunnel-client)
text/               every text that the programs show, in messages.go (used by both programs)
worker/             program for Cloudflare
etc/                settings of the home server, in the same folders as in its /etc
docs/               design documents
```

Both computers have the same code, but each one builds only its own program: `tunnel-client` on the client, `tunnel-server` on the home server.

## Decisions

| Decision | Reason |
|---|---|
| A local proxy, not TUN | It needs no virtual network card and no root, and it is a way to learn about resending |
| Go | One file to run, and the same code works on macOS and Linux |
| Files over SFTP, with the library [pkg/sftp](https://github.com/pkg/sftp) | When `scp` stops in the middle, the file is half new and half old. We write to a temporary name first. `ssh` still does the login |
| All texts in one file, `text/messages.go` | They can be changed without reading the rest of the code |
| Direct by default, relay as a backup | The goal is to use the relay as little as possible |
| Where to connect is only set in `tunnel-server` | If a packet could choose the address, the whole home network would be open |

## Not planned

- Keeping two folders the same: `rsync` can use port 2222 while `tunnel-client` is logged in.
- Managing agents: use `tmux`.
- Showing the state of the home server: [server-dashboard](https://github.com/hyunseop827/server-dashboard) does that. It works over SSH, so the tunnel does not have to know about it.
- An iPhone app or a special browser
- Sharing with other people

## Documents

- [Packet rules](02-protocol.md)
- [Plan](03-plan.md)
- [Security](04-security.md)
- [Finding each other](05-addresses.md)
