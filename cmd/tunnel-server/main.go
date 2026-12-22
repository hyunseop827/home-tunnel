// tunnel-server runs on the home server. It passes what arrives over UDP to sshd.
// systemd/tunnel-server.service starts it at boot.
package main

import (
	"flag"
	"log"

	"tunnel/internal/tunnel"
)

func main() {
	// Until there is encryption (step 5), only the home network may reach this address.
	listen := flag.String("listen", "127.0.0.1:9000", "address to wait for UDP")
	target := flag.String("target", "127.0.0.1:22", "address of sshd")
	flag.IntVar(&tunnel.DropPercent, "drop", 0, "for tests: how many packets to drop on purpose (%)")
	flag.Parse()

	server, err := tunnel.NewServer(*listen, *target)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("waiting for UDP on %s, passing connections to %s", *listen, *target)
	log.Fatal(server.Serve())
}
