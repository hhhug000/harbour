// Package source turns repositories and ZIP uploads into build contexts.
// A context is a gzipped tar, which is only ever unpacked inside a builder
// container.
package source

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

type Limits struct {
	Bytes int64 // total uncompressed size
	Files int
}

var DefaultLimits = Limits{Bytes: 1 << 30, Files: 50_000}

// Info describes a finished context.
type Info struct {
	GeneratedDockerfile bool
	StaticDir           string
}

type packer struct {
	gz     *gzip.Writer
	tw     *tar.Writer
	limits Limits
	files  int
	left   int64
	seen   map[string]bool // slash-separated paths of regular files
}

func newPacker(w io.Writer, limits Limits) *packer {
	gz := gzip.NewWriter(w)
	return &packer{gz: gz, tw: tar.NewWriter(gz), limits: limits, left: limits.Bytes, seen: map[string]bool{}}
}

func (p *packer) count() error {
	if p.files++; p.files > p.limits.Files {
		return fmt.Errorf("source has more than %d files", p.limits.Files)
	}
	return nil
}

func (p *packer) addFile(name string, mode fs.FileMode, size int64, r io.Reader) error {
	if err := p.count(); err != nil {
		return err
	}
	if size < 0 || size > p.left {
		return fmt.Errorf("source is larger than %d MB", p.limits.Bytes>>20)
	}
	p.left -= size
	perm := int64(0o644)
	if mode&0o111 != 0 {
		perm = 0o755
	}
	if err := p.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: name, Mode: perm, Size: size}); err != nil {
		return err
	}
	// The header's size is a claim: read one byte more to catch a lie.
	n, err := io.Copy(p.tw, io.LimitReader(r, size))
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	if _, err := io.ReadFull(r, make([]byte, 1)); n != size || err != io.EOF {
		return fmt.Errorf("%s: size does not match its header", name)
	}
	p.seen[name] = true
	return nil
}

// finish adds a static-site Dockerfile when there is none, and closes the tar.
func (p *packer) finish(dockerfile string, port int) (Info, error) {
	var info Info
	if !p.seen[dockerfile] {
		if dockerfile != "Dockerfile" {
			return info, fmt.Errorf("there is no %s in the source", dockerfile)
		}
		dir, ok := p.staticDir()
		if !ok {
			return info, errors.New("found neither a Dockerfile nor an index.html (looked in the top folder, public, dist, build and _site)")
		}
		info = Info{GeneratedDockerfile: true, StaticDir: dir}
		df := fmt.Sprintf("FROM nginx:alpine\nRUN sed -i -E 's/listen +80;/listen %d;/' /etc/nginx/conf.d/default.conf\nCOPY %s /usr/share/nginx/html\n", port, dir)
		ignore := "**/.*\n**/node_modules\nDockerfile\n"
		p.left += int64(len(df) + len(ignore))
		p.limits.Files += 2
		if err := p.addFile("Dockerfile", 0o644, int64(len(df)), strings.NewReader(df)); err != nil {
			return info, err
		}
		if !p.seen[".dockerignore"] {
			if err := p.addFile(".dockerignore", 0o644, int64(len(ignore)), strings.NewReader(ignore)); err != nil {
				return info, err
			}
		}
	}
	if err := p.tw.Close(); err != nil {
		return info, err
	}
	return info, p.gz.Close()
}

func (p *packer) staticDir() (string, bool) {
	for _, dir := range []string{".", "public", "dist", "build", "_site"} {
		if p.seen[path.Join(dir, "index.html")] {
			return dir, true
		}
	}
	return "", false
}

// PackDir writes dir as a context, leaving out git metadata.
func PackDir(w io.Writer, dir, dockerfile string, port int, limits Limits) (Info, error) {
	p := newPacker(w, limits)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Info{}, err
	}
	defer root.Close()
	err = filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, full)
		if err != nil || rel == "." {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name := filepath.ToSlash(rel)
		switch {
		case d.Type().IsRegular():
			f, err := root.Open(rel)
			if err != nil {
				return err
			}
			defer f.Close()
			return p.addFile(name, info.Mode(), info.Size(), f)
		case d.Type()&fs.ModeSymlink != 0: // kept as a link, never followed here
			target, err := root.Readlink(rel)
			if err != nil {
				return err
			}
			if err := p.count(); err != nil {
				return err
			}
			return p.tw.WriteHeader(&tar.Header{Typeflag: tar.TypeSymlink, Name: name, Linkname: target, Mode: 0o777})
		}
		return fmt.Errorf("%s is not a regular file", name)
	})
	if err != nil {
		return Info{}, err
	}
	return p.finish(dockerfile, port)
}

// CleanDockerfile validates a Dockerfile path relative to the source root.
func CleanDockerfile(name string) (string, error) {
	clean := path.Clean(name)
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\\x00") || slices.Contains(strings.Split(name, "/"), "..") || clean == "." {
		return "", errors.New("the Dockerfile path must stay inside the source")
	}
	return clean, nil
}
