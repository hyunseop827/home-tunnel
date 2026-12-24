// tunnel-client runs on the computer that connects to the home server. It works on macOS and Linux. It opens
// the tunnel and starts ssh, and sends the data of ssh to tunnel-server over UDP.
//
//	tunnel-client keygen   make the keys of this computer (only once)
//	tunnel-client          log in to the home server
package main

import (
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
)

func main() {
	log.SetFlags(0) // no date in front of the messages
	server := flag.String("server", "192.168.0.10:9000", "UDP address of tunnel-server")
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
	client, err := tunnel.NewClient(*server, secret)
	if err != nil {
		log.Fatal(err)
	}
	if err := client.Reach(); err != nil {
		log.Fatal(err)
	}
	log.Printf("connected to the home server (%s)", *server)
	os.Exit(login(client, *server))
}

// login starts ssh in this window and lets it connect through the tunnel. It returns the exit code of ssh.
func login(client *tunnel.Client, server string) int {
	defer client.Close()
	// Only accept connections from 127.0.0.1. Other devices on the same Wi-Fi cannot connect.
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	ln, err := net.ListenTCP("tcp4", local)
	if err != nil { // another tunnel-client has this port, so take any free one
		local.Port = 0
		ln, err = net.ListenTCP("tcp4", local)
	}
	if err != nil {
		log.Print(err)
		return 1
	}
	go client.Serve(ln)

	// ssh must check the key of the home server, not one of 127.0.0.1.
	host, _, _ := net.SplitHostPort(server)
	port := ln.Addr().(*net.TCPAddr).Port
	ssh := exec.Command("ssh", "-p", strconv.Itoa(port), "-o", "HostKeyAlias="+host, "hyunseop@127.0.0.1")
	ssh.Stdin, ssh.Stdout, ssh.Stderr = os.Stdin, os.Stdout, os.Stderr

	if err := ssh.Start(); err != nil {
		log.Print(err)
		return 1
	}
	log.SetOutput(io.Discard) // from here on, the window belongs to ssh

	// When this program is stopped, or the terminal window is closed, ssh must end too.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() { ssh.Process.Signal(<-stop) }()
	ssh.Wait()
	return ssh.ProcessState.ExitCode()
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
