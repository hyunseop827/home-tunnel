// tunnel-server runs on the home server. It passes what arrives over UDP to sshd.
// systemd/tunnel-server.service starts it at boot.
//
//	tunnel-server register PUBLIC_KEY    only let the Mac with this key connect
//	tunnel-server -listen 0.0.0.0:9000   wait for the Mac
package main

import (
	"flag"
	"fmt"
	"log"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:9000", "address to wait for UDP")
	target := flag.String("target", "127.0.0.1:22", "address of sshd")
	folder := flag.String("keys", secure.Folder(), "folder with the public key of the Mac")
	flag.IntVar(&tunnel.DropPercent, "drop", 0, "for tests: how many packets to drop on purpose (%)")
	flag.Parse()

	switch flag.Arg(0) {
	case "":
	case "register":
		if err := secure.Register(*folder, flag.Arg(1)); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Registered. From the next start of tunnel-server on, only the Mac with this key can connect:")
		fmt.Println("sudo systemctl restart tunnel-server")
		return
	default:
		log.Fatalf("unknown command: %s", flag.Arg(0))
	}

	mac, err := secure.LoadPublicKey(*folder)
	if err != nil {
		log.Fatal(err)
	}
	server, err := tunnel.NewServer(*listen, *target, mac)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("waiting for UDP on %s, passing connections to %s", *listen, *target)
	log.Fatal(server.Serve())
}
