// tunnel-mac runs on the Mac. When ssh connects, it sends the data to tunnel-server over UDP.
package main

import (
	"flag"
	"log"
	"net"
	"os"
	"os/signal"
	"syscall"

	"tunnel/internal/tunnel"
)

func main() {
	port := flag.Int("port", 2222, "port on the Mac that ssh connects to")
	server := flag.String("server", "127.0.0.1:9000", "UDP address of tunnel-server")
	flag.IntVar(&tunnel.DropPercent, "drop", 0, "for tests: how many packets to drop on purpose (%)")
	flag.Parse()

	// Only accept connections from 127.0.0.1. Other devices on the same Wi-Fi cannot connect.
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: *port})
	if err != nil {
		log.Fatal(err)
	}
	client, err := tunnel.NewClient(*server)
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
