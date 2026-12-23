# home-tunnel

An SSH tunnel to my home server. It is made to work from outside the home too, without opening a port in the router.

```
ssh ──TCP── tunnel-mac ══UDP══ tunnel-server ──TCP── sshd
     (on the Mac)     (internet)    (on the home server)
```

**Not finished.** For now it only works on the home Wi-Fi, and there is no encryption yet. Do not forward port 9000 in the router before step 5 of the [plan](docs/03-plan.md) is done.

## On the home server

Install it and start it at every boot:

```sh
git clone git@github.com:hyunseop827/home-tunnel.git ~/developer/home-tunnel
cd ~/developer/home-tunnel
go build -o bin/tunnel-server ./cmd/tunnel-server
echo 'net.core.rmem_max = 4194304' | sudo tee /etc/sysctl.d/90-tunnel-server.conf
sudo sysctl -p /etc/sysctl.d/90-tunnel-server.conf
sudo cp systemd/tunnel-server.service /etc/systemd/system/
sudo systemctl enable --now tunnel-server
```

The two lines with `sysctl` allow a receive buffer of 4 MB. Wi-Fi hands over many packets at the same moment. If they do not fit, they get lost and large files are slow. This is a setting of the Linux kernel, so it is the same on every distribution. From Linux 6.18 on, 4 MB is already the normal value. Debian 13 has an older kernel.

Update:

```sh
cd ~/developer/home-tunnel
git pull
go build -o bin/tunnel-server ./cmd/tunnel-server
sudo systemctl restart tunnel-server
```

Then start `tunnel-mac` again too. Both programs must have the same version.

## On the Mac

Keep this running in the folder of this project:

```sh
go run ./cmd/tunnel-mac -server 192.168.0.10:9000
```

Connect in another window:

```sh
ssh -p 2222 hyunseop@127.0.0.1
```

## Documents

- [Architecture](docs/01-architecture.md)
- [Packet rules](docs/02-protocol.md)
- [Plan](docs/03-plan.md)
