package cli

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Folders that are installed or generated. They only matter outside git: in a
// repository .gitignore decides.
var generated = []string{"node_modules", ".venv", "venv", "__pycache__", ".next", ".nuxt", ".output", ".svelte-kit", ".astro", ".turbo", ".cache"}

// listFiles returns what to upload from dir, as slash-separated paths.
func listFiles(ctx context.Context, dir string) ([]string, error) {
	files, err := gitFiles(ctx, dir, "")
	if errors.Is(err, errNoGit) {
		files, err = walkFiles(dir)
	}
	if err != nil {
		return nil, err
	}
	files = slices.DeleteFunc(files, func(name string) bool { return path.Base(name) == linkFile })
	slices.Sort(files)
	return slices.Compact(files), nil // a file with a merge conflict is listed more than once
}

var errNoGit = errors.New("not a git repository")

// gitFiles lists tracked and new files, but none that are ignored.
func gitFiles(ctx context.Context, dir, prefix string) ([]string, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	cmd.Dir = filepath.Join(dir, filepath.FromSlash(prefix))
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		var exit *exec.ExitError
		if errors.Is(err, exec.ErrNotFound) || (errors.As(err, &exit) && bytes.Contains(exit.Stderr, []byte("not a git repository"))) {
			return nil, errNoGit
		}
		if exit != nil {
			return nil, fmt.Errorf("git: %s", bytes.TrimSpace(exit.Stderr))
		}
		return nil, err
	}
	var files []string
	for name := range strings.SplitSeq(string(out), "\x00") {
		if name == "" {
			continue
		}
		full := path.Join(prefix, name)
		info, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(full)))
		if errors.Is(err, fs.ErrNotExist) { // deleted, but not committed yet
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			files = append(files, full)
			continue
		}
		// A submodule, or a repository inside this one.
		if _, err := os.Stat(filepath.Join(dir, filepath.FromSlash(full), ".git")); err != nil {
			continue // a submodule that was never checked out
		}
		inner, err := gitFiles(ctx, dir, full)
		if err != nil {
			return nil, err
		}
		files = append(files, inner...)
	}
	return files, nil
}

func walkFiles(dir string) (files []string, err error) {
	err = filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if full != dir && (d.Name() == ".git" || slices.Contains(generated, d.Name())) {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == ".DS_Store" || secretFile(d.Name()) {
			return nil
		}
		rel, err := filepath.Rel(dir, full)
		files = append(files, filepath.ToSlash(rel))
		return err
	})
	return files, err
}

// secretFile recognises .env files other than examples. In a git repository
// those that matter are ignored already.
func secretFile(name string) bool {
	return name == ".env" || (strings.HasPrefix(name, ".env.") && !slices.Contains([]string{".env.example", ".env.sample", ".env.template"}, name))
}

// pack writes the files to a ZIP. It returns those it had to leave out.
func pack(w io.Writer, dir string, files []string) (skipped []string, err error) {
	root, err := os.OpenRoot(dir) // links cannot lead out of it
	if err != nil {
		return nil, err
	}
	defer root.Close()
	zw := zip.NewWriter(w)
	for _, name := range files {
		local := filepath.FromSlash(name)
		info, err := root.Stat(local)
		if err != nil {
			if link, linkErr := root.Lstat(local); linkErr == nil && link.Mode()&fs.ModeSymlink != 0 {
				skipped = append(skipped, name) // leads nowhere, or out of the project
				continue
			}
			return nil, err
		}
		if !info.Mode().IsRegular() {
			skipped = append(skipped, name) // a linked folder, a socket
			continue
		}
		f, err := root.Open(local)
		if err == nil {
			// Harbour removes a folder around everything. This one makes sure it
			// never takes one of the project's own.
			h := &zip.FileHeader{Name: "project/" + name, Method: zip.Deflate, Modified: info.ModTime()}
			h.SetMode(info.Mode().Perm())
			var entry io.Writer
			if entry, err = zw.CreateHeader(h); err == nil {
				_, err = io.Copy(entry, f)
			}
		}
		if f != nil {
			f.Close()
		}
		if err != nil {
			return nil, err
		}
	}
	return skipped, zw.Close()
}
