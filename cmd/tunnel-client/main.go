// tunnel-client runs on the computer that connects to the home server. It works on macOS and Linux. When ssh
// connects, it sends the data to tunnel-server over UDP.
//
//	tunnel-client keygen                      make the keys of this computer (only once)
//	tunnel-client -server 192.168.0.10:9000   wait for ssh
package main

import (
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
)

func main() {
	port := flag.Int("port", 2222, "port on this computer that ssh connects to")
	server := flag.String("server", "127.0.0.1:9000", "UDP address of tunnel-server")
	folder := flag.String("keys", secure.Folder(), "folder with the keys of this computer")
	flag.Parse()

	switch flag.Arg(0) {
	case "":
	case "keygen":
		keygen(*folder)
		return
	default:
		log.Fatalf("unknown command: %s", flag.Arg(0))
	}

	secret, err := secure.LoadSecretKey(*folder)
	if err != nil {
		log.Fatal(err)
	}
	// Only accept connections from 127.0.0.1. Other devices on the same Wi-Fi cannot connect.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: *port})
	if err != nil {
		log.Fatal(err)
	}
	client, err := tunnel.NewClient(*server, secret)
	if err != nil {
		log.Fatal(err)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stop // Ctrl+C, or the terminal window was closed
		client.Close()
		os.Exit(0)
	}()

	log.Printf("waiting for ssh: ssh -p %d hyunseop@127.0.0.1", *port)
	log.Fatal(client.Serve(ln))
}

// keygen makes the keys of this computer, if there are none yet. Then it shows what to do with the public
// one.
func keygen(folder string) {
	public, made, err := secure.MakeKeys(folder)
	if err != nil {
		log.Fatal(err)
	}
	if made {
		fmt.Printf("Made new keys in %s\n", folder)
	} else {
		fmt.Printf("There already are keys in %s\n", folder)
	}
	fmt.Printf("Now register the public key. Run this on the home server:\n\n  bin/tunnel-server register %s\n\n", public)
}
