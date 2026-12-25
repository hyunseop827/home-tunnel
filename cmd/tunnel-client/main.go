// tunnel-client runs on the computer that connects to the home server. It works on macOS and Linux. It opens
// the tunnel and starts ssh, and sends its data to tunnel-server over UDP.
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
	"tunnel/text"
)

// homeServer is the home server for ssh. It connects to this program, and the tunnel does the rest.
const homeServer = "hyunseop@127.0.0.1"

// hostKeyAlias is the name of the home server in ~/.ssh/known_hosts. Without it, ssh would look for 127.0.0.1.
const hostKeyAlias = "home-server"

func main() {
	log.SetFlags(0) // no date in front of the messages
	server := flag.String("server", "", "")
	var upload, download, keygen, list bool
	var folder, worker string
	flag.BoolVar(&upload, "u", false, "")
	flag.BoolVar(&upload, "upload", false, "")
	flag.BoolVar(&download, "d", false, "")
	flag.BoolVar(&download, "download", false, "")
	flag.StringVar(&folder, "o", "", "")
	flag.StringVar(&folder, "output", "", "")
	flag.BoolVar(&keygen, "k", false, "")
	flag.BoolVar(&keygen, "keygen", false, "")
	flag.StringVar(&worker, "w", "", "")
	flag.StringVar(&worker, "worker", "", "")
	flag.BoolVar(&list, "l", false, "")
	flag.BoolVar(&list, "list", false, "")
	flag.Usage = func() { fmt.Print(text.ClientHelp) }
	flag.Parse()
	var names []string // of the files. Options can come before and after them
	for flag.NArg() > 0 {
		names = append(names, flag.Arg(0))
		flag.CommandLine.Parse(flag.Args()[1:])
	}

	switch {
	case list:
		flag.Usage()
		return
	case upload && download:
		log.Fatal(text.BothWays)
	case upload || download:
		if len(names) == 0 {
			log.Fatal(text.NoNames)
		}
	case len(names) > 0:
		log.Fatalf(text.ClientUnknown, names[0])
	case folder != "":
		log.Fatal(text.OnlyOutput)
	case keygen:
		makeKeys()
		return
	case worker != "":
		if err := tunnel.SaveWorker(secure.Folder(), worker); err != nil {
			log.Fatal(err)
		}
		fmt.Printf(text.ClientSaved+"\n", worker)
		return
	}

	secret, err := secure.LoadSecretKey(secure.Folder())
	if err != nil {
		log.Fatal(err)
	}
	if worker = tunnel.LoadWorker(secure.Folder()); worker == "" && *server == "" {
		log.Fatal(text.ClientNoWorker)
	}
	client, err := tunnel.NewClient(*server, worker, secret)
	if err != nil {
		log.Fatal(err)
	}
	if err := client.Reach(); err != nil {
		log.Fatal(err)
	}
	log.Printf(text.Connected, client.Way())
	ssh, err := connect(client)
	if err != nil {
		log.Fatal(err)
	}
	code := 0
	if upload || download {
		code = copyFiles(ssh, upload, names, folder)
	} else {
		code = logIn(ssh)
	}
	client.Close()
	os.Exit(code)
}

// connect lets ssh connect through the tunnel. It returns ssh with the options for that.
func connect(client *tunnel.Client) (*exec.Cmd, error) {
	// Only accept connections from 127.0.0.1. Other devices on the same Wi-Fi cannot connect.
	local := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	ln, err := net.ListenTCP("tcp4", local)
	if err != nil { // another tunnel-client has this port, so take any free one
		local.Port = 0
		ln, err = net.ListenTCP("tcp4", local)
	}
	if err != nil {
		return nil, err
	}
	go client.Serve(ln)
	port := ln.Addr().(*net.TCPAddr).Port
	log.SetOutput(io.Discard) // from here on, the window belongs to ssh
	return exec.Command("ssh", "-o", "Port="+strconv.Itoa(port), "-o", "HostKeyAlias="+hostKeyAlias), nil
}

// logIn starts ssh in this window. It returns the exit code of ssh.
func logIn(ssh *exec.Cmd) int {
	ssh.Args = append(ssh.Args, homeServer)
	ssh.Stdin, ssh.Stdout, ssh.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := ssh.Start(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// When tunnel-client is stopped, or the terminal window is closed, ssh must end too.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() { ssh.Process.Signal(<-stop) }()
	ssh.Wait()
	return ssh.ProcessState.ExitCode()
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
		fmt.Printf(text.KeysMade+"\n", folder)
	} else {
		fmt.Printf(text.KeysThere+"\n", folder)
	}
	fmt.Printf(text.RegisterKey+"\n", public)
}
