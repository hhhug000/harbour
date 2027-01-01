// Package cli is the harbour command: sign in, then deploy the folder you are in.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

const usage = `Usage: harbour <command>

  login <address>     Sign in, for example: harbour login harbour.example.com
  deploy              Deploy the folder you are in
  logs                Follow what the project prints
  open                Open the project in the browser
  projects            List your projects
  link [project]      Connect this folder to a project that exists already
  whoami              Show who is signed in, and where
  logout              Sign out
  version             Show the version of this command

Options of deploy:
  --name <name>       Name of a new project, without asking
  --address <name>    The part of its address before the domain
  --detach            Do not wait for the deployment to finish
`

type app struct {
	ctx     context.Context
	version string
	in      *bufio.Reader
	out     io.Writer
	err     io.Writer
	ask     bool // somebody is there to answer
}

// Run carries out a command and returns the exit status.
func Run(ctx context.Context, version string, args []string) int {
	a := &app{ctx: ctx, version: version, in: bufio.NewReader(os.Stdin), out: os.Stdout, err: os.Stderr, ask: isTerminal(os.Stdin) && isTerminal(os.Stderr)}
	err := a.run(args)
	switch {
	case err == nil:
		return 0
	case errors.Is(err, context.Canceled):
		return 130
	case errors.Is(err, errFailed):
		return 1
	}
	fmt.Fprintln(a.err, "Error:", err)
	return 1
}

// errFailed means that the reason has been shown already.
var errFailed = errors.New("failed")

func isTerminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func (a *app) run(args []string) error {
	command := "help"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var o deployOptions
	if command == "deploy" {
		flags.StringVar(&o.name, "name", "", "")
		flags.StringVar(&o.address, "address", "", "")
		flags.BoolVar(&o.detach, "detach", false, "")
	}
	if err := flags.Parse(args); errors.Is(err, flag.ErrHelp) {
		command = "help"
	} else if err != nil {
		return fmt.Errorf("%w (see: harbour help)", err)
	}
	args = flags.Args()
	most := 0
	if command == "login" || command == "link" {
		most = 1
	}
	if len(args) > most && command != "help" {
		return fmt.Errorf("%s does not take %q (see: harbour help)", command, args[most])
	}
	first := ""
	if len(args) > 0 {
		first = args[0]
	}
	switch command {
	case "login":
		return a.login(first)
	case "logout":
		return a.logout()
	case "whoami":
		return a.whoami()
	case "deploy":
		return a.deploy(o)
	case "logs":
		return a.logs()
	case "open":
		return a.open()
	case "projects", "ls":
		return a.projects()
	case "link":
		return a.link(first)
	case "version", "--version", "-v":
		fmt.Fprintln(a.out, a.version)
		return nil
	case "help", "--help", "-h":
		fmt.Fprint(a.out, usage)
		return nil
	}
	return fmt.Errorf("there is no command %q (see: harbour help)", command)
}

// question asks for one line; an empty answer means fallback.
func (a *app) question(text, fallback string) (string, error) {
	if fallback != "" {
		text += " [" + fallback + "]"
	}
	fmt.Fprint(a.err, text+": ")
	type answer struct {
		line string
		err  error
	}
	read := make(chan answer, 1)
	go func() { line, err := a.in.ReadString('\n'); read <- answer{line, err} }()
	select {
	case <-a.ctx.Done():
		fmt.Fprintln(a.err)
		return "", a.ctx.Err()
	case r := <-read:
		line := strings.TrimSpace(r.line)
		if r.err != nil && line == "" {
			return "", errors.New("no answer")
		}
		if line == "" {
			line = fallback
		}
		return line, nil
	}
}

// browse opens an address, if this looks like a machine with a browser.
func browse(address string) bool {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", address)
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", address)
	default:
		if os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
			return false
		}
		cmd = exec.Command("xdg-open", address)
	}
	if os.Getenv("SSH_CONNECTION") != "" || cmd.Start() != nil {
		return false
	}
	go cmd.Wait()
	return true
}
