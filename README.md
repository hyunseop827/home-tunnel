# home-tunnel

An SSH tunnel to my home server. It is made to work from outside the home too, without opening a port in the router.

```
ssh ──TCP── tunnel-client ══UDP══ tunnel-server ──TCP── sshd
     (on the client)     (internet)    (on the home server)
```

The client is the computer that connects to the home server. It can be a Mac or a computer with Linux.

**Not finished.** For now it only works on the home Wi-Fi. The next steps are in the [plan](docs/03-plan.md).

## Install

Both computers need Go 1.24 or newer. Only one client can connect. It has a secret key, and the home server only knows the public key that belongs to it. This works like `~/.ssh/authorized_keys`.

1. Clone the project on both computers. On the home server it has to be this folder, because the service file uses it:

   ```sh
   git clone git@github.com:hyunseop827/home-tunnel.git ~/developer/home-tunnel
   cd ~/developer/home-tunnel
   ```

2. Build only its own program on each computer. On the client:

   ```sh
   go build -o bin/tunnel-client ./cmd/tunnel-client
   ```

   On the home server:

   ```sh
   go build -o bin/tunnel-server ./cmd/tunnel-server
   ```

3. Make the keys on the client. This prints the public key:

   ```sh
   bin/tunnel-client -k
   ```

4. Register the public key on the home server:

   ```sh
   bin/tunnel-server -r PUBLIC_KEY
   ```

5. On the home server, allow a receive buffer of 4 MB. Packets wait there until `tunnel-server` reads them. If it is too small, some of them get lost and large files are slow. The first line copies the setting, and the second one makes it work right away:

   ```sh
   sudo cp etc/sysctl.d/90-tunnel-server.conf /etc/sysctl.d/
   sudo sysctl -p /etc/sysctl.d/90-tunnel-server.conf
   ```

   How much is allowed without this depends on the Linux version: 208 KB on Debian 13 (Linux 6.12), but 4 MB from Linux 6.18 on.

6. On the home server, let systemd start `tunnel-server` now and at every boot:

   ```sh
   sudo cp etc/systemd/system/tunnel-server.service /etc/systemd/system/
   sudo systemctl enable --now tunnel-server
   ```

7. On the home server, let `ssh` accept only keys. Otherwise anybody who can reach it can keep guessing the password. First check on the client that `ssh hyunseop@192.168.0.10` does not ask for a password. If it does, run `ssh-copy-id hyunseop@192.168.0.10` there. Then copy the setting, check it for mistakes and load it:

   ```sh
   sudo cp etc/ssh/sshd_config.d/00-key-only.conf /etc/ssh/sshd_config.d/
   sudo sshd -t && sudo systemctl reload ssh
   ```

   Keep this window open until `ssh` works in a new one. The password still works at the keyboard of the home server.

## Connect

On the client:

| Command | What it does |
|---|---|
| `bin/tunnel-client` | Logs in to the home server. `exit` ends it |
| `bin/tunnel-client -p FILE` | Sends a file to the home folder of the home server |
| `bin/tunnel-client -g FILE` | Gets a file from there and saves it in `~/Downloads` |
| `bin/tunnel-client -l` | Shows the list of all options |

FILE can also be a folder. To use another folder, add it at the end: `-p notes.txt developer`. Names on the home server start in the home folder, so write `developer`, not `~/developer`. A file with the same name is replaced.

If the home server is not at `192.168.0.10:9000`, add `--server ADDRESS:PORT`.

## Update

Run `git pull` on both computers and build again (step 2). Both programs must have the same version. Then restart them. On the home server:

```sh
sudo cp etc/systemd/system/tunnel-server.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl restart tunnel-server
```

On the client, log out and start `tunnel-client` again.

## Change the key

To connect from another computer, do steps 1 to 4 with it as the client and restart `tunnel-server`. The new key replaces the old one. Also add its `ssh` key to `~/.ssh/authorized_keys` on the home server.

If somebody else gets the secret key, delete `~/.config/home-tunnel/key` on the client and do the same from step 3 on.

## Documents

- [Architecture](docs/01-architecture.md)
- [Packet rules](docs/02-protocol.md)
- [Plan](docs/03-plan.md)
- [Security](docs/04-security.md)
