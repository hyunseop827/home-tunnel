package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path"
	"strings"
	"syscall"

	"github.com/pkg/sftp"

	"tunnel/internal/files"
)

// copyFiles sends files to the home server, or gets them from there. ssh logs in, and SFTP copies the files through
// it. It returns the exit code for tunnel-client.
func copyFiles(ssh *exec.Cmd, upload bool, names []string, folder string) int {
	ssh.Args = append(ssh.Args, "-s", homeServer, "sftp")
	ssh.Stderr = os.Stderr
	in, _ := ssh.StdinPipe()
	out, _ := ssh.StdoutPipe()
	// Ctrl-C must not end ssh, because the file that is only half there still has to be removed.
	signal.Ignore(os.Interrupt, syscall.SIGHUP)
	err := ssh.Start()
	signal.Reset(os.Interrupt, syscall.SIGHUP)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer ssh.Wait()
	home, err := sftp.NewClientPipe(out, in, sftp.UseConcurrentWrites(true))
	if err != nil {
		return 1 // ssh has already said why
	}
	defer home.Close()

	ctx, cancel := context.WithCancelCause(context.Background())
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	go func() {
		<-stop
		signal.Reset() // if this takes too long, a second Ctrl-C ends the program at once
		cancel(errors.New("stopped. Only the files above are complete"))
	}()

	info, _ := os.Stdout.Stat()
	copier := files.Copier{Home: home, Out: os.Stdout, Live: info.Mode()&os.ModeCharDevice != 0, Replace: replace(ctx)}
	if upload {
		if folder == "" {
			folder = "." // the home folder
		}
		err = copier.Upload(ctx, names, folder)
	} else {
		if folder == "" {
			folder = os.ExpandEnv("$HOME/Downloads")
		}
		err = copier.Download(ctx, names, folder)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	return 0
}

// replace asks if these files may be replaced. Without a "y" they stay as they are.
func replace(ctx context.Context) func(old []string) bool {
	return func(old []string) bool {
		var names []string
		for _, name := range old {
			names = append(names, path.Base(name))
		}
		fmt.Printf("Already in %s: %s\nReplace? (y/n) ", path.Dir(old[0]), strings.Join(names, ", "))
		answer := make(chan string)
		go func() {
			var line string
			fmt.Scanln(&line)
			answer <- line
		}()
		select {
		case line := <-answer:
			return strings.HasPrefix(strings.ToLower(line), "y")
		case <-ctx.Done():
			fmt.Println()
			return false
		}
	}
}
