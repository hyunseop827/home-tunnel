// tunnel-client runs on the computer that connects to the home server. It works on macOS and Linux. It opens
// the tunnel and starts ssh or scp, and sends their data to tunnel-server over UDP.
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
	"path/filepath"
	"strconv"
	"syscall"

	"tunnel/internal/secure"
	"tunnel/internal/tunnel"
)

const help = `Usage: tunnel-client [OPTION]

Without an option it logs in to the home server. "exit" ends it.

  -p, --put FILE [FOLDER]   send a file to the home server (to the home folder)
  -g, --get FILE [FOLDER]   get a file from the home server (to ~/Downloads)
  -k, --keygen              make the keys of this computer (only once)
  -l, --list, -h, --help    show this list

FILE can also be a folder. With FOLDER, the files go there.

  --server ADDRESS:PORT     address of tunnel-server (192.168.0.10:9000)
  --keys FOLDER             folder with the keys (~/.config/home-tunnel)
`

// homeServer is the home server for ssh and scp. They connect to this program, and the tunnel does the rest.
const homeServer = "hyunseop@127.0.0.1"

func main() {
	log.SetFlags(0) // no date in front of the messages
	server := flag.String("server", "192.168.0.10:9000", "")
	keys := flag.String("keys", secure.Folder(), "")
	var put, get string
	var keygen, list bool
	flag.StringVar(&put, "p", "", "")
	flag.StringVar(&put, "put", "", "")
	flag.StringVar(&get, "g", "", "")
	flag.StringVar(&get, "get", "", "")
	flag.BoolVar(&keygen, "k", false, "")
	flag.BoolVar(&keygen, "keygen", false, "")
	flag.BoolVar(&list, "l", false, "")
	flag.BoolVar(&list, "list", false, "")
	flag.Usage = func() { fmt.Print(help) }
	flag.Parse()

	folder := "." // the home folder of the home server
	if get != "" {
		home, _ := os.UserHomeDir()
		folder = filepath.Join(home, "Downloads")
	}
	if flag.NArg() > 0 {
		folder = flag.Arg(0)
	}
	folder += "/" // so that scp does not make a file with this name if there is no such folder

	command := []string{"ssh", homeServer}
	switch {
	case list:
		flag.Usage()
		return
	case flag.NArg() > 1:
		log.Fatal("too many names. Only one file or folder at a time (see tunnel-client -l)")
	case put != "" && get != "":
		log.Fatal("only one of -p and -g at a time")
	case put != "":
		command = []string{"scp", "-r", put, homeServer + ":" + folder}
	case get != "":
		if _, err := os.Stat(folder); err != nil {
			log.Fatal(err)
		}
		command = []string{"scp", "-r", homeServer + ":" + get, folder}
	case flag.NArg() > 0:
		log.Fatalf("unknown option: %s (see tunnel-client -l)", flag.Arg(0))
	case keygen:
		makeKeys(*keys)
		return
	}

	secret, err := secure.LoadSecretKey(*keys)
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
	os.Exit(run(client, *server, command))
}

// run starts ssh or scp in this window and lets it connect through the tunnel. It returns its exit code.
func run(client *tunnel.Client, server string, command []string) int {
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
	args := append([]string{"-o", "Port=" + strconv.Itoa(port), "-o", "HostKeyAlias=" + host}, command[1:]...)
	program := exec.Command(command[0], args...)
	program.Stdin, program.Stdout, program.Stderr = os.Stdin, os.Stdout, os.Stderr

	if err := program.Start(); err != nil {
		log.Print(err)
		return 1
	}
	log.SetOutput(io.Discard) // from here on, the window belongs to the program

	// When tunnel-client is stopped, or the terminal window is closed, the program must end too.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() { program.Process.Signal(<-stop) }()
	program.Wait()
	return program.ProcessState.ExitCode()
}

// makeKeys makes the keys of this computer, if there are none yet. Then it shows what to do with the public
// one.
func makeKeys(folder string) {
	public, made, err := secure.MakeKeys(folder)
	if err != nil {
		log.Fatal(err)
	}
	if made {
		fmt.Printf("Made new keys in %s\n", folder)
	} else {
		fmt.Printf("There already are keys in %s\n", folder)
	}
	fmt.Printf("Now register the public key. Run this on the home server:\n\n  bin/tunnel-server -r %s\n\n", public)
}
