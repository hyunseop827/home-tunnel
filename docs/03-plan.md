# Plan

Go to the next step only after the goal of the current one is reached.

Status: draft (2026-12-22)

| Step | What to build | Goal |
|---|---|---|
| 0 | Preparation | `ssh` to the home server without a password |
| 1 | Both programs on one computer | `ssh` to the home server through our programs |
| 2 | Numbers, ACKs, sending again | `ssh` survives when 10% of the packets are lost |
| 3 | `tunnel-server` on the home server | `ssh` and `scp` work on the home Wi-Fi |
| 4 | Many pieces at a time | Sending 1GB is at least half as fast as plain `scp` |
| 5 | Encryption | Only the registered client can connect |
| 6 | Hole punching and the Worker | Connect from a Wi-Fi outside the home |
| 7 | Relay and automatic start | Connects even if the direct way is blocked, and runs after a reboot |

**Do not open a way in from outside the home before step 5 is done.**

## Step 0: Preparation

- [x] Install Go on the Mac: `brew install go`
- [x] Get an SSH key (uses the existing one)
- [x] Register the key on the home server: `ssh-copy-id hyunseop@192.168.0.10`
- [x] Check that it connects without a password: `ssh hyunseop@192.168.0.10`
- [ ] Turn off password login once the key works (see below)
- [x] Check the CPU of the home server: `x86_64`
- [ ] Set a fixed IP for the home server in the router: `192.168.0.10`
- [x] Keep the laptop on when the lid is closed (see below)
- [ ] Check the NAT at home: ask two STUN servers from the same UDP socket and compare the ports. If they differ, a direct connection is hard, so build the relay of step 7 earlier
- [ ] (Recommended) Install Tailscale on the home server for emergencies

Keep one connection open while turning off password login. If something goes wrong, undo it there.

```
echo 'PasswordAuthentication no' | sudo tee /etc/ssh/sshd_config.d/10-key-only.conf
sudo sshd -t && sudo systemctl reload ssh
```

The lid setting takes effect after a reboot.

```
sudo mkdir -p /etc/systemd/logind.conf.d
printf '[Login]\nHandleLidSwitch=ignore\n' | sudo tee /etc/systemd/logind.conf.d/lid.conf
```

## Step 1: Both programs on one computer

Both programs run on the client. With `192.168.0.10:22` as the address that `tunnel-server` connects to, this can be tested without installing anything on the home server.

- [x] Make and read packets, with tests
- [x] Handle HELLO, OPEN, DATA, FIN, RESET, NO_SESSION
- [x] Handle several streams at the same time
- [x] `tunnel-client` only accepts connections from `127.0.0.1`
- [x] A real `ssh` from the client to the home server

Add this to `~/.ssh/config` on the client to avoid typing a long command every time. After that, `ssh home` connects.

```
Host home
  HostName 127.0.0.1
  Port 2222
  User hyunseop
  HostKeyAlias homeserver
```

To learn: TCP and UDP sockets, doing several things at once in Go

## Step 2: Numbers, ACKs, sending again

- [x] An option that drops packets on purpose. First see how `ssh` breaks with it (removed after step 5, because the automatic tests do the same)
- [x] Put received pieces in order
- [x] ACKs and sending again
- [x] Automatic tests with lost, mixed up and doubled packets
- [x] Run with `-drop 10` on the client and `ssh` to the home server

To learn: how TCP protects data

## Step 3: Move to the home server

How to start both programs is in the [README](../README.md).

- [x] PING and PONG, end sessions that were quiet for a long time
- [x] `tunnel-server` ends the connections when `tunnel-client` stops
- [x] A systemd service that starts `tunnel-server` as a normal account, not as root
- [x] Start the service on the home server
- [x] Check `ssh` and `scp`
- [x] Close the lid of the client for a few minutes and check that `ssh` goes on

Typing in `ssh` is quick, but it is normal that files are slow. It sends one piece and waits for the answer. On the home Wi-Fi this was 0.2 MB/s.

To learn: running and managing programs on Linux

## Step 4: Speed

- [x] Send many pieces at a time
- [x] Send less when a queue gets long or pieces get lost
- [x] Measure with a simulated network (see below)
- [x] Send the same large file with plain `scp` and through the tunnel, and compare
- [x] Check that typing in `ssh` stays quick while the file is being sent

100 MB on the home Wi-Fi (2026-12-23):

| Direction | Plain `scp` | Tunnel |
|---|---|---|
| Mac to home server | 9.0 MB/s | 8.6 MB/s |
| Home server to Mac | 10.0 MB/s | 9.4 MB/s |

At first the tunnel only sent 5.3 MB/s. The receive buffer of the home server was too small, so 0.5% of the packets got lost there (`RcvbufErrors` in `/proc/net/snmp`). The setting for it is in the [README](../README.md).

Both programs with a real `ssh` and `scp` over a simulated network (2026-12-22):

| Network | Measured | Plain | Tunnel |
|---|---|---|---|
| 100 Mbit/s, 30 ms | file | 10.2 MB/s | 10.1 MB/s |
| The same, but 1% gets lost | file | 0.5 MB/s | 8 MB/s |
| The same, nothing gets lost | a typed letter during `scp` | 111 ms | 51 ms |
| 20 Mbit/s, 30 ms, a router with a long queue | a typed letter during `scp` | 749 ms | 52 ms |

To learn: sliding window, congestion control

## Step 5: Encryption

How it works is in the [security document](04-security.md).

- [x] Make a key on the client and register the public one on the home server
- [x] Make new keys for every session (with a Noise library)
- [x] Block replay attacks
- [x] Check that a key that is not registered is refused
- [x] Limit what the service can reach on the home server (systemd sandbox options)

Checked with the real home server (2026-12-23): `tunnel-server` refused a key that is not registered, and `systemd-analyze security` says 1.3 (0 is best, 10 is worst).

100 MB with encryption, on the same Wi-Fi as in step 4. It is only one try, and the Wi-Fi changes all the time:

| Direction | Plain `scp` | Tunnel |
|---|---|---|
| Mac to home server | 10.5 MB/s | 7.4 MB/s |
| Home server to Mac | 7.3 MB/s | 6.7 MB/s |

To learn: key exchange, authenticated encryption

## Step 6: Hole punching and the Worker

Write the document about exchanging addresses first.

- [ ] Find the outside address with STUN
- [ ] Get hole punching to work with outside addresses typed in by hand
- [ ] Exchange the addresses automatically through the Worker
- [ ] Use the home address when both are at home
- [ ] Test on the Wi-Fi of a cafe and on a phone hotspot

To learn: NAT, STUN, hole punching

## Step 7: Relay and automatic start

- [ ] Relay through the Worker if there is no direct connection within 5 seconds
- [ ] While relaying, try the direct way again every 30 seconds
- [ ] Stay connected when the Wi-Fi changes
- [ ] Start `tunnel-client` automatically too
- [ ] Run Claude Code inside `tmux`, disconnect and check on it later

To learn: systemd, WebSocket
