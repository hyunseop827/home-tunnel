// tunnel-server runs on the home server. It passes what arrives over UDP to sshd.
// etc/systemd/system/tunnel-server.service starts it at boot.
package main

import (
	"flag"
	"fmt"
	"log"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
)

const help = `Usage: tunnel-server [OPTION]

Without -r it waits for the client. systemd starts it at boot.

  -r, --register PUBLIC_KEY   only let the client with this key connect
  -l, --list, -h, --help      show this list

  --listen ADDRESS:PORT       address to wait for UDP (127.0.0.1:9000)
  --target ADDRESS:PORT       address of sshd (127.0.0.1:22)
  --keys FOLDER               folder with the registered key (~/.config/home-tunnel)
`

func main() {
	listen := flag.String("listen", "127.0.0.1:9000", "")
	target := flag.String("target", "127.0.0.1:22", "")
	keys := flag.String("keys", secure.Folder(), "")
	var register string
	var list bool
	flag.StringVar(&register, "r", "", "")
	flag.StringVar(&register, "register", "", "")
	flag.BoolVar(&list, "l", false, "")
	flag.BoolVar(&list, "list", false, "")
	flag.Usage = func() { fmt.Print(help) }
	flag.Parse()

	if list {
		flag.Usage()
		return
	}
	if flag.NArg() > 0 {
		log.Fatalf("unknown option: %s (see tunnel-server -l)", flag.Arg(0))
	}
	if register != "" {
		if err := secure.Register(*keys, register); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Registered. From the next start of tunnel-server on, only the client with this key can connect:")
		fmt.Println("sudo systemctl restart tunnel-server")
		return
	}

	client, err := secure.LoadPublicKey(*keys)
	if err != nil {
		log.Fatal(err)
	}
	server, err := tunnel.NewServer(*listen, *target, client)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("waiting for UDP on %s, passing connections to %s", *listen, *target)
	log.Fatal(server.Serve())
}
