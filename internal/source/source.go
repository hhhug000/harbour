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

type packer struct {
	gz     *gzip.Writer
	tw     *tar.Writer
	limits Limits
	files  int
	left   int64
	ignore string // the source's own .dockerignore
}

func newPacker(w io.Writer, limits Limits) *packer {
	gz := gzip.NewWriter(w)
	return &packer{gz: gz, tw: tar.NewWriter(gz), limits: limits, left: limits.Bytes}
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
	return nil
}

// finish adds the generated Dockerfile, if there is one, and closes the tar.
func (p *packer) finish(gen *plan) error {
	if gen != nil {
		ignore := gen.ignore
		if p.ignore != "" {
			ignore = p.ignore + "\n" + ignore
		}
		p.left += int64(len(gen.dockerfile) + len(ignore))
		p.limits.Files += 2
		for _, f := range [][2]string{{"Dockerfile", gen.dockerfile}, {"Dockerfile.dockerignore", ignore}} {
			if err := p.addFile(f[0], 0o644, int64(len(f[1])), strings.NewReader(f[1])); err != nil {
				return err
			}
		}
	}
	if err := p.tw.Close(); err != nil {
		return err
	}
	return p.gz.Close()
}

// inFolder returns a file's path in the context, which holds only folder.
func inFolder(folder, name string) (string, bool) {
	if folder == "" {
		return name, true
	}
	return strings.CutPrefix(name, folder+"/")
}

// readable is the most of one file that is read to detect a project.
const readable = 8 << 20

// PackDir writes dir as a context, leaving out git metadata.
func PackDir(w io.Writer, dir string, o Options, limits Limits) (Info, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Info{}, err
	}
	defer root.Close()
	t := tree{names: map[string]bool{}, load: func(name string) []byte {
		f, err := root.Open(filepath.FromSlash(name))
		if err != nil {
			return nil
		}
		defer f.Close()
		b, _ := io.ReadAll(io.LimitReader(f, readable))
		return b
	}}
	err = walk(dir, func(rel string, d fs.DirEntry) error {
		if d.Type().IsRegular() {
			t.names[filepath.ToSlash(rel)] = true
		}
		return nil
	})
	if err != nil {
		return Info{}, err
	}
	gen, info, err := detect(t, o)
	if err != nil {
		return info, err
	}
	p := newPacker(w, limits)
	p.ignore = t.in(info.Folder).read(".dockerignore")
	err = walk(dir, func(rel string, d fs.DirEntry) error {
		name, ok := inFolder(info.Folder, filepath.ToSlash(rel))
		if !ok {
			return nil
		}
		stat, err := d.Info()
		if err != nil {
			return err
		}
		switch {
		case d.Type().IsRegular():
			f, err := root.Open(rel)
			if err != nil {
				return err
			}
			defer f.Close()
			return p.addFile(name, stat.Mode(), stat.Size(), f)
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
		return info, err
	}
	return info, p.finish(gen)
}

// walk visits everything but folders and git metadata.
func walk(dir string, visit func(rel string, d fs.DirEntry) error) error {
	return filepath.WalkDir(dir, func(full string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, full)
		if err != nil {
			return err
		}
		return visit(rel, d)
	})
}

// CleanPath validates a path relative to the source root. Empty stays empty.
func CleanPath(name string) (string, error) {
	if name = strings.TrimSpace(name); name == "" {
		return "", nil
	}
	if path.IsAbs(name) || strings.ContainsAny(name, "\\\x00\r\n") || slices.Contains(strings.Split(name, "/"), "..") {
		return "", errors.New("must stay inside the source")
	}
	if name = path.Clean(name); name == "." {
		return "", nil
	}
	return name, nil
}
