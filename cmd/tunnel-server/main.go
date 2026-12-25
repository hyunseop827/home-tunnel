// tunnel-server runs on the home server. It passes what arrives over UDP to sshd.
// etc/systemd/system/tunnel-server.service starts it at boot.
package main

import (
	"flag"
	"fmt"
	"log"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
	"tunnel/text"
)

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
	flag.Usage = func() { fmt.Print(text.ServerHelp) }
	flag.Parse()

	switch {
	case list:
		flag.Usage()
		return
	case flag.NArg() > 0:
		log.Fatalf(text.ServerUnknown, flag.Arg(0))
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
		log.Print(text.ServerNoWorker)
	}
	server, err := tunnel.NewServer(*listen, *target, worker, client)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf(text.Waiting, *listen, *target)
	log.Fatal(server.Serve())
}

// saved tells what to do after -r or -w.
func saved(err error) {
	if err != nil {
		log.Fatal(err)
	}
	fmt.Print(text.ServerSaved + "\n")
}
