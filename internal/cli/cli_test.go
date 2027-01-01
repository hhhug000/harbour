package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func write(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		full := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func names(t *testing.T, dir string) (files, skipped []string) {
	t.Helper()
	list, err := listFiles(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if skipped, err = pack(&buf, dir, list); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		files = append(files, strings.TrimPrefix(f.Name, "project/"))
	}
	return files, skipped
}

func TestFiles(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, map[string]string{"secret": "x"})
	write(t, dir, map[string]string{
		"index.html": "x", ".env": "KEY=1", ".env.example": "KEY=", linkFile: "{}", "node_modules/a/index.js": "x", "src/a b.js": "x", "ignored.log": "x",
	})
	for name, target := range map[string]string{"inside": "index.html", "leaves": filepath.Join(outside, "secret"), "up": "../../etc/passwd", "folder": "src", "broken": "nope"} {
		if err := os.Symlink(target, filepath.Join(dir, name)); err != nil {
			t.Skip("no symbolic links here")
		}
	}
	got, skipped := names(t, dir)
	if want := []string{".env.example", "ignored.log", "index.html", "inside", "src/a b.js"}; !slices.Equal(got, want) {
		t.Errorf("without git: %q", got)
	}
	if want := []string{"broken", "folder", "leaves", "up"}; !slices.Equal(skipped, want) {
		t.Errorf("left out: %q", skipped)
	}

	git := func(in string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com"}, args...)...)
		cmd.Dir = filepath.Join(dir, in)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %s", args, out)
		}
	}
	for _, name := range []string{"inside", "leaves", "up", "folder", "broken"} {
		os.Remove(filepath.Join(dir, name))
	}
	write(t, dir, map[string]string{".gitignore": "*.log\n.env\nnode_modules\n", "deleted": "x", "nested/own.txt": "x", "nested/skip.tmp": "x", "nested/.gitignore": "*.tmp\n"})
	git("", "init", "-q")
	git("", "add", "deleted")
	os.Remove(filepath.Join(dir, "deleted"))
	git("nested", "init", "-q")
	if got, _ := names(t, dir); !slices.Equal(got, []string{".env.example", ".gitignore", "index.html", "nested/.gitignore", "nested/own.txt", "src/a b.js"}) {
		t.Errorf("with git: %q", got)
	}
	if got, _ := names(t, filepath.Join(dir, "src")); !slices.Equal(got, []string{"a b.js"}) {
		t.Errorf("a folder of a repository: %q", got)
	}
}

func TestSlugAndAddress(t *testing.T) {
	for in, want := range map[string]string{"My Blog!": "my-blog", "--a__b": "a-b", "日本": "", strings.Repeat("a", 62) + "-b": strings.Repeat("a", 62)} {
		if got := slug(in); got != want {
			t.Errorf("slug(%q) = %q", in, got)
		}
	}
	for in, want := range map[string]string{
		"harbour.example.com": "https://harbour.example.com", "https://H.example.com/account": "https://h.example.com",
		"http://harbour.localhost:8088": "http://harbour.localhost:8088", "http://harbour.example.com": "", "": "", "https://u:p@example.com": "",
	} {
		if got, err := serverURL(in); got != want || (err == nil) != (want != "") {
			t.Errorf("serverURL(%q) = %q, %v", in, got, err)
		}
	}
}

// The connection may drop in the middle of a deployment.
func TestStreamResumes(t *testing.T) {
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Last-Event-ID"))
		if len(asked) == 1 {
			fmt.Fprint(w, "id: 7\nevent: log\ndata: \"one\"\n\n: keep-alive\n\nid: 8\nevent: log\ndata: \"lo")
			return
		}
		fmt.Fprint(w, "id: 8\nevent: log\ndata: \"two\"\n\nevent: done\ndata: {}\n\n")
	}))
	defer srv.Close()
	var got []string
	err := newClient(srv.URL, "t").stream(context.Background(), "/x", func(event string, data []byte) error {
		if event == "done" {
			return errDone
		}
		var line string
		if err := json.Unmarshal(data, &line); err != nil {
			return err
		}
		got = append(got, line)
		return nil
	})
	if err != nil || !slices.Equal(got, []string{"one", "two"}) || !slices.Equal(asked, []string{"", "7"}) {
		t.Fatalf("%q %q %v", got, asked, err)
	}
}

func TestTokenStaysHere(t *testing.T) {
	var leaked string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { leaked = r.Header.Get("Authorization") }))
	defer other.Close()
	srv := httptest.NewServer(http.RedirectHandler(other.URL, http.StatusFound))
	defer srv.Close()
	if err := newClient(srv.URL, "secret").call(context.Background(), "GET", "/me", nil, nil); err == nil || leaked != "" {
		t.Fatalf("followed a redirect: %v, %q", err, leaked)
	}
}
