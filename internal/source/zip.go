package source

import (
	"archive/zip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode/utf8"
)

// ErrBadZip wraps every reason an upload is refused.
var ErrBadZip = errors.New("this ZIP file cannot be used")

func badZip(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadZip, fmt.Sprintf(format, args...))
}

// checkZip validates every entry and returns the regular files, with a folder
// that wraps the whole archive removed.
func checkZip(zr *zip.Reader, limits Limits) (map[string]*zip.File, []string, error) {
	files := map[string]*zip.File{}
	var names []string
	var total uint64
	for _, f := range zr.File {
		name := f.Name
		if !utf8.ValidString(name) || strings.ContainsAny(name, "\\\x00") || path.IsAbs(name) ||
			slices.Contains(strings.Split(name, "/"), "..") || (len(name) > 1 && name[1] == ':') {
			return nil, nil, badZip("unsafe path %q", name)
		}
		if f.Mode()&fs.ModeType != 0 && !f.Mode().IsDir() {
			return nil, nil, badZip("%q is a link or special file", name)
		}
		if f.Flags&1 != 0 {
			return nil, nil, badZip("%q is encrypted", name)
		}
		if strings.HasSuffix(name, "/") || f.Mode().IsDir() || strings.HasPrefix(name, "__MACOSX/") || path.Base(name) == ".DS_Store" {
			continue
		}
		name = path.Clean(name)
		if files[name] != nil {
			return nil, nil, badZip("%q appears twice", name)
		}
		if len(files) >= limits.Files {
			return nil, nil, badZip("more than %d files", limits.Files)
		}
		if f.UncompressedSize64 > uint64(limits.Bytes) {
			return nil, nil, badZip("larger than %d MB uncompressed", limits.Bytes>>20)
		}
		if total += f.UncompressedSize64; total > uint64(limits.Bytes) {
			return nil, nil, badZip("larger than %d MB uncompressed", limits.Bytes>>20)
		}
		files[name] = f
		names = append(names, name)
	}
	if len(files) == 0 {
		return nil, nil, badZip("it is empty")
	}
	for name := range files { // a path cannot be both a file and a folder
		for dir := path.Dir(name); dir != "."; dir = path.Dir(dir) {
			if files[dir] != nil {
				return nil, nil, badZip("%q is both a file and a folder", dir)
			}
		}
	}
	top, _, nested := strings.Cut(names[0], "/")
	for _, n := range names {
		nested = nested && strings.HasPrefix(n, top+"/")
	}
	if nested {
		stripped := map[string]*zip.File{}
		for i, n := range names {
			names[i] = strings.TrimPrefix(n, top+"/")
			stripped[names[i]] = files[n]
		}
		files = stripped
	}
	slices.Sort(names)
	return files, names, nil
}

// CheckZip validates an upload without unpacking it.
func CheckZip(r io.ReaderAt, size int64, limits Limits) error {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return badZip("%v", err)
	}
	_, _, err = checkZip(zr, limits)
	return err
}

// PackZip converts an upload into a context without writing its files to disk.
func PackZip(w io.Writer, r io.ReaderAt, size int64, o Options, limits Limits) (Info, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return Info{}, badZip("%v", err)
	}
	files, names, err := checkZip(zr, limits)
	if err != nil {
		return Info{}, err
	}
	t := tree{names: map[string]bool{}, load: func(name string) []byte {
		rc, err := files[name].Open()
		if err != nil {
			return nil
		}
		defer rc.Close()
		b, _ := io.ReadAll(io.LimitReader(rc, readable))
		return b
	}}
	for _, name := range names {
		t.names[name] = true
	}
	gen, info, err := detect(t, o)
	if err != nil {
		return info, err
	}
	p := newPacker(w, limits)
	p.ignore = t.in(info.Folder).read(".dockerignore")
	for _, full := range names {
		name, ok := inFolder(info.Folder, full)
		if !ok {
			continue
		}
		f := files[full]
		rc, err := f.Open()
		if err != nil {
			return Info{}, badZip("%s: %v", name, err)
		}
		err = p.addFile(name, f.Mode(), int64(f.UncompressedSize64), rc)
		rc.Close()
		if err != nil {
			return Info{}, badZip("%v", err)
		}
	}
	return info, p.finish(gen)
}
