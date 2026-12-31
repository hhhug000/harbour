package source

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"
)

// Git clones repositories, refusing private addresses unless allowed.
type Git struct{ AllowPrivate []netip.Prefix }

type Commit struct{ SHA, Message string }

// CheckURL accepts plain http(s) repository URLs without credentials.
func CheckURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.Path == "" {
		return errors.New("enter an http or https repository URL")
	}
	if u.User != nil {
		return errors.New("put the access token in the token field, not in the URL")
	}
	return nil
}

// Clone fetches the newest commit of branch into dir. Output goes to log.
func (g *Git) Clone(ctx context.Context, dir, repo, branch, username, token string, log func(string)) (Commit, error) {
	if err := CheckURL(repo); err != nil {
		return Commit{}, err
	}
	if token != "" && !strings.HasPrefix(repo, "https://") && len(g.AllowPrivate) == 0 {
		return Commit{}, errors.New("refusing to send an access token over plain http")
	}
	proxy, stop, err := g.startProxy()
	if err != nil {
		return Commit{}, err
	}
	defer stop()

	config := [][2]string{{"http.proxy", proxy}, {"credential.helper", ""}, {"core.hooksPath", "/dev/null"}}
	if token != "" {
		if username == "" {
			username = "x-access-token"
		}
		basic := base64.StdEncoding.EncodeToString([]byte(username + ":" + token))
		u, _ := url.Parse(repo)
		// Scoped to the host, so a redirect elsewhere does not carry it.
		config = append(config, [2]string{"http." + u.Scheme + "://" + u.Host + "/.extraHeader", "Authorization: Basic " + basic})
	}
	env := []string{
		"PATH=" + os.Getenv("PATH"), "HOME=/nonexistent", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0",
		"GIT_ALLOW_PROTOCOL=http:https", "GIT_LFS_SKIP_SMUDGE=1", fmt.Sprintf("GIT_CONFIG_COUNT=%d", len(config)),
	}
	for i, kv := range config { // through the environment, so secrets stay out of argv
		env = append(env, fmt.Sprintf("GIT_CONFIG_KEY_%d=%s", i, kv[0]), fmt.Sprintf("GIT_CONFIG_VALUE_%d=%s", i, kv[1]))
	}
	args := []string{"clone", "--depth=1", "--single-branch", "--no-tags"}
	if branch != "" {
		if strings.HasPrefix(branch, "-") {
			return Commit{}, errors.New("invalid branch name")
		}
		args = append(args, "--branch", branch)
	}
	cmd := exec.CommandContext(ctx, "git", append(args, "--", repo, dir)...)
	cmd.Env = env
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err = cmd.Run()
	for sc := bufio.NewScanner(&out); sc.Scan(); {
		log(sc.Text())
	}
	if err != nil {
		if ctx.Err() != nil {
			return Commit{}, fmt.Errorf("git clone: %w", ctx.Err())
		}
		return Commit{}, errors.New("git clone failed")
	}
	show := exec.CommandContext(ctx, "git", "-C", dir, "log", "-1", "--format=%H%n%s")
	show.Env = env
	line, err := show.Output()
	if err != nil {
		return Commit{}, fmt.Errorf("git log: %w", err)
	}
	sha, message, _ := strings.Cut(strings.TrimSpace(string(line)), "\n")
	return Commit{SHA: sha, Message: message}, nil
}

func (g *Git) allowed(addr netip.Addr) bool {
	addr = addr.Unmap()
	for _, p := range g.AllowPrivate {
		if p.Contains(addr) {
			return true
		}
	}
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !carrierNAT.Contains(addr) && !nat64.Contains(addr)
}

var (
	carrierNAT = netip.MustParsePrefix("100.64.0.0/10") // also used by Tailscale
	nat64      = netip.MustParsePrefix("64:ff9b::/96")
)

// startProxy runs a loopback proxy for one clone. Checking addresses as they
// are dialled covers redirects and DNS names that change between lookups.
func (g *Git) startProxy() (string, func(), error) {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		ap, err := netip.ParseAddrPort(address)
		if err != nil {
			return err
		}
		if !g.allowed(ap.Addr()) {
			return fmt.Errorf("%s is a private address", ap.Addr())
		}
		return nil
	}}
	transport := &http.Transport{DialContext: dialer.DialContext, Proxy: nil}
	refuse := func(w http.ResponseWriter, err error) {
		http.Error(w, "blocked by Harbour: "+err.Error(), http.StatusForbidden)
	}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			if !r.URL.IsAbs() {
				http.Error(w, "not a proxy request", http.StatusBadRequest)
				return
			}
			r.RequestURI = ""
			r.Header.Del("Proxy-Connection")
			res, err := transport.RoundTrip(r)
			if err != nil {
				refuse(w, err)
				return
			}
			defer res.Body.Close()
			for k, v := range res.Header {
				w.Header()[k] = v
			}
			w.WriteHeader(res.StatusCode)
			io.Copy(w, res.Body)
			return
		}
		up, err := dialer.DialContext(r.Context(), "tcp", r.Host)
		if err != nil {
			refuse(w, err)
			return
		}
		defer up.Close()
		w.WriteHeader(http.StatusOK)
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		go func() { io.Copy(up, rw); up.(*net.TCPConn).CloseWrite() }()
		io.Copy(conn, up)
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", nil, err
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go srv.Serve(ln)
	return "http://" + ln.Addr().String(), func() { srv.Close(); transport.CloseIdleConnections() }, nil
}
