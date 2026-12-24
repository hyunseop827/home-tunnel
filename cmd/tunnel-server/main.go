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

Without an option it waits for the client. systemd starts it at boot.

  -l, --list, -h, --help      show this list

Only once, to set it up:

  -r, --register PUBLIC_KEY   only let the client with this key connect
  -w, --worker ADDRESS        save the address of the Worker

To change where it listens and connects to:

  --listen ADDRESS:PORT       address to wait for UDP (127.0.0.1:9000)
  --target ADDRESS:PORT       address of sshd (127.0.0.1:22)
`

func main() {
	listen := flag.String("listen", "127.0.0.1:9000", "")
	target := flag.String("target", "127.0.0.1:22", "")
	var register, worker string
	var list bool
	flag.StringVar(&register, "r", "", "")
	flag.StringVar(&register, "register", "", "")
	flag.StringVar(&worker, "w", "", "")
	flag.StringVar(&worker, "worker", "", "")
	flag.BoolVar(&list, "l", false, "")
	flag.BoolVar(&list, "list", false, "")
	flag.Usage = func() { fmt.Print(help) }
	flag.Parse()

	switch {
	case list:
		flag.Usage()
		return
	case flag.NArg() > 0:
		log.Fatalf("unknown option: %s (see tunnel-server -l)", flag.Arg(0))
	case register != "":
		saved(secure.Register(secure.Folder(), register))
		return
	case worker != "":
		saved(tunnel.SaveWorker(secure.Folder(), worker))
		return
	}

	client, err := secure.LoadPublicKey(secure.Folder())
	if err != nil {
		log.Fatal(err)
	}
	if worker = tunnel.LoadWorker(secure.Folder()); worker == "" {
		log.Print("the address of the Worker is not saved yet, so the client cannot find this computer. Run this first: tunnel-server -w ADDRESS")
	}
	server, err := tunnel.NewServer(*listen, *target, worker, client)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("waiting for UDP on %s, passing connections to %s", *listen, *target)
	log.Fatal(server.Serve())
}

// saved tells what to do after -r or -w.
func saved(err error) {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("Saved. tunnel-server uses it from the next start on:\n\n  sudo systemctl restart tunnel-server\n\n")
}
