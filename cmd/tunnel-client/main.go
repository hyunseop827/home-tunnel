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

  -p, --put FILE [FOLDER]   send a file or a folder to the home server
  -g, --get FILE [FOLDER]   get a file or a folder from the home server
  -l, --list, -h, --help    show this list

Only once, to set it up:

  -k, --keygen              make the keys of this computer
  -w, --worker ADDRESS      save the address of the Worker

To find a problem:

  --server ADDRESS:PORT     connect to this address, without the Worker

Examples:

  tunnel-client -p a.txt             a.txt goes to the home folder of the home server
  tunnel-client -p a.txt developer   a.txt goes to the folder developer there
  tunnel-client -g a.txt             a.txt comes from the home folder there to ~/Downloads
  tunnel-client -g a.txt .           a.txt comes from there to this folder
`

// homeServer is the home server for ssh and scp. They connect to this program, and the tunnel does the rest.
const homeServer = "hyunseop@127.0.0.1"

// hostKeyAlias is the name of the home server in ~/.ssh/known_hosts. Without it, ssh would look for 127.0.0.1.
const hostKeyAlias = "home-server"

func main() {
	log.SetFlags(0) // no date in front of the messages
	server := flag.String("server", "", "")
	var put, get, worker string
	var keygen, list bool
	flag.StringVar(&put, "p", "", "")
	flag.StringVar(&put, "put", "", "")
	flag.StringVar(&get, "g", "", "")
	flag.StringVar(&get, "get", "", "")
	flag.BoolVar(&keygen, "k", false, "")
	flag.BoolVar(&keygen, "keygen", false, "")
	flag.StringVar(&worker, "w", "", "")
	flag.StringVar(&worker, "worker", "", "")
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
		makeKeys()
		return
	case worker != "":
		if err := tunnel.SaveWorker(secure.Folder(), worker); err != nil {
			log.Fatal(err)
		}
		fmt.Printf("Saved. The home server needs it too. Run this there:\n\n  bin/tunnel-server -w %s\n\n", worker)
		return
	}

	secret, err := secure.LoadSecretKey(secure.Folder())
	if err != nil {
		log.Fatal(err)
	}
	if worker = tunnel.LoadWorker(secure.Folder()); worker == "" && *server == "" {
		log.Fatal("the address of the Worker is not saved yet. Run this first: tunnel-client -w ADDRESS")
	}
	client, err := tunnel.NewClient(*server, worker, secret)
	if err != nil {
		log.Fatal(err)
	}
	if err := client.Reach(); err != nil {
		log.Fatal(err)
	}
	log.Printf("connected to the home server (%s)", client.Way())
	os.Exit(run(client, command))
}

// run starts ssh or scp in this window and lets it connect through the tunnel. It returns its exit code.
func run(client *tunnel.Client, command []string) int {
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

	port := ln.Addr().(*net.TCPAddr).Port
	args := append([]string{"-o", "Port=" + strconv.Itoa(port), "-o", "HostKeyAlias=" + hostKeyAlias}, command[1:]...)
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
func makeKeys() {
	folder := secure.Folder()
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
