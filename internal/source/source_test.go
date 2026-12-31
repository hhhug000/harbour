package source

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"io"
	"io/fs"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name, body string
	mode       fs.FileMode
}

func makeZip(t *testing.T, entries ...entry) *bytes.Reader {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		h.SetMode(0o644 | e.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, e.body)
	}
	zw.Close()
	return bytes.NewReader(buf.Bytes())
}

func untar(t *testing.T, r io.Reader) map[string]string {
	t.Helper()
	gz, err := gzip.NewReader(r)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(tr)
		out[h.Name] = string(b) + h.Linkname
	}
}

func TestPackZip(t *testing.T) {
	z := makeZip(t, entry{name: "site/index.html", body: "hi"}, entry{name: "site/css/a.css", body: "x"}, entry{name: "__MACOSX/junk"})
	var out bytes.Buffer
	info, err := PackZip(&out, z, z.Size(), Options{}, DefaultLimits)
	if err != nil {
		t.Fatal(err)
	}
	files := untar(t, &out)
	if files["index.html"] != "hi" || files["css/a.css"] != "x" || len(files) != 4 || info.Framework != "Static site" {
		t.Fatalf("%+v %v", info, files)
	}
	if !strings.Contains(files["Dockerfile"], "COPY . /site") {
		t.Fatal(files["Dockerfile"])
	}

	z = makeZip(t, entry{name: "Dockerfile", body: "FROM scratch"})
	out.Reset()
	if info, err = PackZip(&out, z, z.Size(), Options{}, DefaultLimits); err != nil || info.Framework != "Dockerfile" || untar(t, &out)["Dockerfile"] != "FROM scratch" {
		t.Fatalf("own Dockerfile: %+v, %v", info, err)
	}
	z = makeZip(t, entry{name: "main.rs"})
	if _, err = PackZip(io.Discard, z, z.Size(), Options{}, DefaultLimits); err == nil {
		t.Fatal("accepted a source with nothing to serve")
	}
}

func TestZipRejects(t *testing.T) {
	small := Limits{Bytes: 100, Files: 3}
	for name, entries := range map[string][]entry{
		"parent path":     {{name: "../evil"}},
		"nested parent":   {{name: "a/../../evil"}},
		"absolute":        {{name: "/etc/passwd"}},
		"backslash":       {{name: `..\evil`}},
		"drive":           {{name: "C:/evil"}},
		"NUL":             {{name: "a\x00b"}},
		"symlink":         {{name: "link", body: "/etc/passwd", mode: fs.ModeSymlink}},
		"device":          {{name: "dev", mode: fs.ModeDevice}},
		"duplicate":       {{name: "a"}, {name: "./a"}},
		"file and folder": {{name: "a"}, {name: "a/b"}},
		"too large":       {{name: "a", body: strings.Repeat("0", 60)}, {name: "b", body: strings.Repeat("0", 60)}},
		"too many":        {{name: "a"}, {name: "b"}, {name: "c"}, {name: "d"}},
		"empty":           {},
	} {
		z := makeZip(t, entries...)
		if err := CheckZip(z, z.Size(), small); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := CheckZip(strings.NewReader("nope"), 4, small); err == nil {
		t.Error("accepted a non-ZIP")
	}
}

func TestZipWithFalseSize(t *testing.T) {
	z := makeZip(t, entry{name: "index.html", body: strings.Repeat("A", 5000)})
	raw, _ := io.ReadAll(z)
	// The writer puts the sizes in the central directory; claim 10 bytes.
	i := bytes.LastIndex(raw, []byte("PK\x01\x02"))
	copy(raw[i+24:], []byte{10, 0, 0, 0})
	r := bytes.NewReader(raw)
	if _, err := PackZip(io.Discard, r, r.Size(), Options{}, DefaultLimits); err == nil {
		t.Fatal("accepted a file larger than its header says")
	}
}

func TestCleanPath(t *testing.T) {
	for _, bad := range []string{"/Dockerfile", "../Dockerfile", "a/../../b", `a\b`, "a\nb"} {
		if _, err := CleanPath(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	for in, want := range map[string]string{"": "", ".": "", " ./docker/Dockerfile": "docker/Dockerfile", "web/": "web"} {
		if got, err := CleanPath(in); err != nil || got != want {
			t.Errorf("%q: got %q, %v", in, got, err)
		}
	}
}

// gitServer serves one repository over HTTP, optionally behind a password.
func gitServer(t *testing.T, password string) string {
	t.Helper()
	root := t.TempDir()
	run := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	run("init", "-q", "-b", "main", "work")
	os.WriteFile(filepath.Join(root, "work/index.html"), []byte("from git"), 0o644)
	os.Symlink("/etc/passwd", filepath.Join(root, "work/link"))
	run("-C", "work", "add", ".")
	run("-C", "work", "commit", "-q", "-m", "first commit")
	run("clone", "-q", "--bare", "work", "repo.git")
	run("-C", "repo.git", "config", "http.uploadpack", "true")
	path, err := exec.Command("git", "--exec-path").Output()
	if err != nil {
		t.Fatal(err)
	}
	backend := filepath.Join(strings.TrimSpace(string(path)), "git-http-backend")
	if _, err := os.Stat(backend); err != nil {
		t.Skip("git-http-backend is not installed")
	}
	h := &cgi.Handler{Path: backend, Env: []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1"}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, got, _ := r.BasicAuth(); got != password {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + "/repo.git"
}

func TestClone(t *testing.T) {
	repo := gitServer(t, "token")
	local := &Git{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}
	var log strings.Builder
	write := func(s string) { log.WriteString(s + "\n") }
	dir := filepath.Join(t.TempDir(), "src")
	commit, err := local.Clone(context.Background(), dir, repo, "main", "", "token", write)
	if err != nil || len(commit.SHA) != 40 || commit.Message != "first commit" {
		t.Fatalf("%+v, %v\n%s", commit, err, log.String())
	}
	var out bytes.Buffer
	if _, err := PackDir(&out, dir, Options{}, DefaultLimits); err != nil {
		t.Fatal(err)
	}
	files := untar(t, &out)
	if files["index.html"] != "from git" || files["link"] != "/etc/passwd" || len(files) != 4 {
		t.Fatalf("unexpected context: %v", files)
	}

	if _, err := local.Clone(context.Background(), dir+"2", repo, "main", "", "wrong", write); err == nil {
		t.Fatal("cloned with a wrong token")
	}
	log.Reset()
	if _, err := (&Git{}).Clone(context.Background(), dir+"3", repo, "main", "", "", write); err == nil || !strings.Contains(log.String(), "403") {
		t.Fatalf("private address: %v\n%s", err, log.String())
	}
	for _, bad := range []string{"file:///etc", "ssh://git@host/x", "https://u:p@host/x", "ext::sh -c id", "--upload-pack=x"} {
		if _, err := local.Clone(context.Background(), dir+"4", bad, "", "", "", write); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestPrivateAddresses(t *testing.T) {
	g := &Git{AllowPrivate: []netip.Prefix{netip.MustParsePrefix("10.1.0.0/16")}}
	for addr, want := range map[string]bool{
		"140.82.121.4": true, "10.1.2.3": true, "10.2.0.1": false, "127.0.0.1": false, "169.254.169.254": false,
		"::1": false, "::ffff:127.0.0.1": false, "fd00::1": false, "100.100.100.100": false, "0.0.0.0": false, "224.0.0.1": false,
	} {
		if g.allowed(netip.MustParseAddr(addr)) != want {
			t.Errorf("%s: want allowed=%v", addr, want)
		}
	}
}
