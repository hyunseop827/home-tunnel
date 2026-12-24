# Security

How the two programs know each other, and how the packets are encrypted.

Status: draft (2026-12-24)

`ssh` already encrypts everything inside the tunnel. The tunnel needs its own encryption for another reason: anybody on the internet can send packets to it. It must know which ones come from the client and throw away all others.

## What it protects against

| Attack | What stops it |
|---|---|
| A stranger tries to connect | Only the client has the right secret key. A stranger does not even get an answer |
| Somebody pretends to be the home server | `ssh` notices it, because the host key is wrong |
| Somebody on the way reads or changes packets | Every packet is encrypted and has a check value |
| Somebody records packets and sends them again (replay) | Every packet number is accepted only once |
| Somebody records packets and steals the secret key later | Every session has its own keys, and they are never saved |
| Somebody takes over the Worker | It only gets encrypted packets and the outside addresses of the two computers |

It does not hide that the two computers talk to each other, when and how much. Somebody on the way can also always stop the packets. And it does not help if somebody gets into one of the two computers.

Like most `ssh` keys, it depends on elliptic curves. Since December 2026 there are [hints](https://words.filippo.io/nsa-advisory/) that they are weaker than people thought, but this is not confirmed. What is sent stays secret even then, because `ssh` also uses [another method](https://www.openssh.org/pq.html).

## The keys

This works like `~/.ssh/authorized_keys`. The client has a secret key and a public key that belongs to it. The home server only has the public one. With it, `tunnel-server` can check that the other side has the secret key. But nobody can calculate the secret key from the public one.

| File in `~/.config/home-tunnel/` | Where | What |
|---|---|---|
| `key` | Client | The secret key. It never leaves the client |
| `key.pub` | Client | The public key that belongs to it |
| `client.pub` | Home server | The public key of the client. There is only one |

- `tunnel-client -k` makes the keys. `tunnel-server -r` saves the public one on the home server. Do this at home, because whoever can register a key can connect.
- The public key is no secret, but do not publish it. Somebody who knows it still cannot connect, but gets an answer and can keep the CPU busy.
- The same goes for the address of the Worker. Somebody who knows it can use up the free requests of the day. Somebody who also knows the public key can go to the room of the two programs and disturb them there. That is why the address is not in this project.
- Like `ssh`, the programs do not start if other accounts can read the secret key or change the registered one.
- If the client gets lost, delete `client.pub` on the home server and restart `tunnel-server`. Also remove the key of the client from `~/.ssh/authorized_keys`.
- `ssh` still asks for its own key inside the tunnel. So there are two locks.

## Starting a session

The two sides make new keys with the handshake `KNpsk0` of the [Noise Protocol Framework](https://noiseprotocol.org).

```
tunnel-client                                     tunnel-server
  makes a new pair of keys
  HELLO     new public key, check value   ───▶   is the check value right?
                                                 makes a new pair of keys
            ◀───  HELLO_OK  new public key, check value
  Both calculate the same two keys for the session, one for each direction.
  PING      (encrypted)                   ───▶   this is the client, so the session counts
```

1. The keys of the session come from the two new pairs and the pair of the client. So only the client can calculate them from the HELLO_OK. They are only in memory and only for this session.
2. The check value in the HELLO is made with the public key of the client. If it is wrong, do not answer. This check takes a few microseconds and comes first, so a flood of wrong packets does not keep the CPU busy.
3. A right HELLO does not prove that it is the client. Somebody could have recorded it, or only know the public key. So the session only counts when the first encrypted packet arrives. After 10 seconds without such a packet, forget the session.
4. If the same HELLO arrives again, send the same HELLO_OK again. The first one may have been lost.

## All other packets

Where everything is in a packet is written in the [packet rules](02-protocol.md).

1. Encrypt with ChaCha20-Poly1305. It needs a number that is never used twice with the same key. That is the packet number.
2. The header is readable, but the check value covers it too. So nobody can change it.
3. First look at the check value. If it is wrong, drop the packet without an answer.
4. Then look at the packet number. Remember the highest one and which of the 8,192 before it have arrived. Drop a packet that arrived before or is older than that.
5. Only then use the address and the content. So a stranger cannot move a session to another address or end it.

## When tunnel-server restarts

After a restart `tunnel-server` has lost the keys of the session. It cannot encrypt a message that says so, and if it was not encrypted, anybody could fake it to cut the connection. So it says nothing. When `tunnel-client` gets no answer any more, it asks for a new session, and puts the number of the old one into the HELLO. The HELLO_OK says if the old session is still known. Both are encrypted.

## Fewer rights for tunnel-server

If there is a mistake in `tunnel-server`, it should not be able to do much. With settings in the [service file](../etc/systemd/system/tunnel-server.service), systemd takes away what it does not need: the other files in the home folder, writing files, seeing other programs, using devices, getting more rights and using too much memory.

## Decisions

| Decision | Reason |
|---|---|
| One registered public key, not the same secret key on both computers | The secret key never leaves the client, and there is no secret on the home server |
| No key for the home server | `ssh` already checks the home server with `~/.ssh/known_hosts`. So only one key has to be registered |
| New pairs of keys (X25519) for every session | They protect old recordings if the secret key gets stolen |
| Noise, with the library [flynn/noise](https://github.com/flynn/noise) | Own encryption nearly always has mistakes. Many people have checked Noise, and other tunnels like [Nebula](https://github.com/slackhq/nebula) use this library |
| ChaCha20-Poly1305, not AES-GCM | With AES-GCM a key must be changed after a certain number of packets. Here it does not have to |
| The same keys until the session ends | Simple. `ssh` changes its own keys inside the tunnel anyway |
| No answer to strangers | Somebody who scans the internet does not find the tunnel |

## How to check it

- `go test ./...` tries another key, the public key alone, changed bits, packets that arrive twice, fake answers, random bytes and a restart of `tunnel-server`.
- By hand, at home: make other keys with `HOME=/tmp/other bin/tunnel-client -k` and start `HOME=/tmp/other bin/tunnel-client --server 192.168.0.10:9000`. It must get no answer, and the log of `tunnel-server` must say that its key is not registered.
- `systemd-analyze security tunnel-server` shows what the service may still do.
