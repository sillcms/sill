package deploy

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WriteSiteZip writes the regular files under buildDir as one ZIP at out.
func WriteSiteZip(ctx context.Context, buildDir, out string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := filepath.Abs(buildDir)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return fmt.Errorf("static ZIP build directory: %w", err)
	}
	out, err = filepath.Abs(out)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(out), ".sitezip-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	keep := false
	defer func() {
		_ = tmp.Close()
		if !keep {
			_ = os.Remove(tmpName)
		}
	}()

	zw := zip.NewWriter(tmp)
	writeErr := writeZipDir(ctx, zw, root, root, "", map[string]bool{})
	if closeErr := zw.Close(); writeErr == nil {
		writeErr = closeErr
	}
	if writeErr == nil {
		if err := tmp.Close(); err != nil {
			writeErr = err
		}
	}
	if writeErr != nil {
		return writeErr
	}
	if err := os.Rename(tmpName, out); err != nil {
		return err
	}
	keep = true
	return nil
}

func writeZipDir(ctx context.Context, zw *zip.Writer, root, dir, prefix string, ancestors map[string]bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if ancestors[canonical] {
		return fmt.Errorf("static ZIP directory %s leads to a folder already being walked", prefix)
	}
	ancestors[canonical] = true
	defer delete(ancestors, canonical)

	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		path := filepath.Join(dir, entry.Name())
		name := entry.Name()
		if prefix != "" {
			name = prefix + "/" + entry.Name()
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode&fs.ModeSymlink != 0 {
			resolved, err := filepath.EvalSymlinks(path)
			if err != nil {
				return fmt.Errorf("static ZIP link %s: %w", name, err)
			}
			inside, err := filepath.Rel(root, resolved)
			if err != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
				return fmt.Errorf("static ZIP link %s leaves the build", name)
			}
			target, err := os.Stat(resolved)
			if err != nil {
				return fmt.Errorf("static ZIP link %s: %w", name, err)
			}
			if target.IsDir() {
				if ancestors[resolved] {
					return fmt.Errorf("static ZIP link %s leads to a folder already being walked", name)
				}
				if err := writeZipDir(ctx, zw, root, resolved, name, ancestors); err != nil {
					return err
				}
				continue
			}
			if !target.Mode().IsRegular() {
				continue
			}
			if err := writeZipFile(ctx, zw, resolved, name); err != nil {
				return err
			}
			continue
		}
		if info.IsDir() {
			if err := writeZipDir(ctx, zw, root, path, name, ancestors); err != nil {
				return err
			}
			continue
		}
		if mode.IsRegular() {
			if err := writeZipFile(ctx, zw, path, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeZipFile(ctx context.Context, zw *zip.Writer, path, name string) error {
	if !safeZipPath(name) {
		return fmt.Errorf("static ZIP path %q is not a safe relative path", name)
	}
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(w, contextReader{ctx: ctx, reader: in})
	closeErr := in.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

type contextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

func safeZipPath(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.ContainsRune(name, '\\') || strings.ContainsRune(name, '\x00') {
		return false
	}
	for segment := range strings.SplitSeq(name, "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
	}
	return true
}
