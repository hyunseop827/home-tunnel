# home-tunnel

An SSH tunnel to my home server. It is made to work from outside the home too, without opening a port in the router.

```
ssh ──TCP── tunnel-client ══UDP══ tunnel-server ──TCP── sshd
     (on the client)     (internet)    (on the home server)
```

The client is the computer that connects to the home server. It can be a Mac or a computer with Linux.

**Not finished.** For now it only works on the home Wi-Fi. The next steps are in the [plan](docs/03-plan.md).

## Install

Only one client can connect. It has a secret key, and the home server only knows the public key that belongs to it. This works like `~/.ssh/authorized_keys`.

1. On the home server, build `tunnel-server`:

   ```sh
   git clone git@github.com:hyunseop827/home-tunnel.git ~/developer/home-tunnel
   cd ~/developer/home-tunnel
   go build -o bin/tunnel-server ./cmd/tunnel-server
   ```

2. On the client, make the keys in the folder of this project. This prints the public key:

   ```sh
   go run ./cmd/tunnel-client keygen
   ```

3. On the home server, register the public key and start `tunnel-server` at every boot:

   ```sh
   bin/tunnel-server register PUBLIC_KEY
   echo 'net.core.rmem_max = 4194304' | sudo tee /etc/sysctl.d/90-tunnel-server.conf
   sudo sysctl -p /etc/sysctl.d/90-tunnel-server.conf
   sudo cp systemd/tunnel-server.service /etc/systemd/system/
   sudo systemctl enable --now tunnel-server
   ```

The two lines with `sysctl` allow a receive buffer of 4 MB. Wi-Fi hands over many packets at the same moment. If they do not fit, they get lost and large files are slow. This is a setting of the Linux kernel, so it is the same on every distribution. From Linux 6.18 on, 4 MB is already the normal value. Debian 13 has an older kernel.

## Connect

Keep this running on the client, in the folder of this project:

```sh
go run ./cmd/tunnel-client -server 192.168.0.10:9000
```

Connect in another window:

```sh
ssh -p 2222 hyunseop@127.0.0.1
```

## Update

On the home server:

```sh
cd ~/developer/home-tunnel
git pull
go build -o bin/tunnel-server ./cmd/tunnel-server
sudo cp systemd/tunnel-server.service /etc/systemd/system/
sudo systemctl daemon-reload
sudo systemctl restart tunnel-server
```

Then start `tunnel-client` again too. Both programs must have the same version.

If somebody else gets the secret key, delete `~/.config/home-tunnel/key` on the client, run `keygen` again, register the new public key and restart both programs.

To connect from another computer, run `keygen` there and register its public key. It replaces the old one.

## Documents

- [Architecture](docs/01-architecture.md)
- [Packet rules](docs/02-protocol.md)
- [Plan](docs/03-plan.md)
- [Security](docs/04-security.md)
