package cli

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
)

type user struct {
	Name  string
	Email *string
}

const loginTimeout = 10 * time.Minute

// login asks the user to approve this command in the dashboard. The browser
// only ever sees the hash of the secret that collects the sign-in, so what is
// in its history is worthless.
func (a *app) login(address string) error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	if address == "" {
		address = c.Current
	}
	if address == "" {
		if !a.ask {
			return errors.New("say where to sign in: harbour login harbour.example.com")
		}
		if address, err = a.question("Address of your Harbour", ""); err != nil {
			return err
		}
	}
	server, err := serverURL(address)
	if err != nil {
		return err
	}
	secret := make([]byte, 32)
	rand.Read(secret) // never returns an error
	sum := sha256.Sum256([]byte(hex.EncodeToString(secret)))
	challenge := hex.EncodeToString(sum[:])
	request := map[string]string{"secret": hex.EncodeToString(secret)}
	api := newClient(server, "")

	// Find a wrong address before sending anybody to it.
	var answer struct {
		Token string
		User  user
	}
	collect := func() (bool, error) {
		err := api.call(a.ctx, "POST", "/cli/token", request, &answer)
		if hasStatus(err, 404) {
			var e *apiError
			if errors.As(err, &e); !strings.Contains(e.Message, "approved") {
				return false, fmt.Errorf("%s is not a Harbour, or one that is too old for this command", server)
			}
			return false, nil
		}
		return err == nil && answer.Token != "", err
	}
	if _, err := collect(); err != nil {
		return err
	}
	name, _ := os.Hostname()
	page := server + "/cli?" + url.Values{"request": {challenge}, "name": {name}}.Encode()
	fmt.Fprintf(a.err, "Your code is %s-%s\n\n", strings.ToUpper(challenge[:4]), strings.ToUpper(challenge[4:8]))
	if browse(page) {
		fmt.Fprintf(a.err, "Approve it in your browser. If no page opened, go to:\n  %s\n\n", page)
	} else {
		fmt.Fprintf(a.err, "Open this page and approve it:\n  %s\n\n", page)
	}
	fmt.Fprintln(a.err, "Waiting...")
	failures := 0
	for deadline := time.Now().Add(loginTimeout); ; {
		select {
		case <-a.ctx.Done():
			return a.ctx.Err()
		case <-time.After(2 * time.Second):
		}
		done, err := collect()
		if done {
			break
		}
		if err == nil {
			failures = 0
		} else if failures++; failures > 5 || a.ctx.Err() != nil {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New("nobody approved it in time; try again")
		}
	}
	old := c.Tokens[server]
	c.Current, c.Tokens[server] = server, answer.Token
	if err := c.save(); err != nil {
		return err
	}
	if old != "" { // replaced; it may have run out already
		newClient(server, old).call(a.ctx, "POST", "/logout", nil, nil)
	}
	fmt.Fprintf(a.err, "Signed in as %s. Go to a project's folder and run: harbour deploy\n", answer.User.Name)
	return nil
}

// signedIn returns a client for server, or for the one signed in to last.
func signedIn(server string) (*client, error) {
	c, err := loadConfig()
	if err != nil {
		return nil, err
	}
	if server == "" {
		server = c.Current
	}
	if server == "" {
		return nil, errors.New("you are not signed in; run: harbour login <address>")
	}
	if c.Tokens[server] == "" {
		return nil, fmt.Errorf("you are not signed in to %s; run: harbour login %s", server, server)
	}
	return newClient(server, c.Tokens[server]), nil
}

func (a *app) logout() error {
	c, err := loadConfig()
	if err != nil {
		return err
	}
	server := c.Current
	if c.Tokens[server] == "" {
		return errors.New("you are not signed in")
	}
	err = newClient(server, c.Tokens[server]).call(a.ctx, "POST", "/logout", nil, nil)
	if err != nil && !hasStatus(err, 401) {
		return err
	}
	delete(c.Tokens, server)
	c.Current = ""
	for other := range c.Tokens {
		c.Current = other
	}
	if err := c.save(); err != nil {
		return err
	}
	fmt.Fprintf(a.err, "Signed out of %s\n", server)
	return nil
}

func (a *app) whoami() error {
	api, err := signedIn("")
	if err != nil {
		return err
	}
	var u user
	if err := api.call(a.ctx, "GET", "/me", nil, &u); err != nil {
		return err
	}
	fmt.Fprintf(a.out, "%s at %s\n", u.Name, api.url)
	return nil
}
