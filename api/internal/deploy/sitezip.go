package deploy

import (
	"archive/zip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// WriteSiteZip writes the regular files under buildDir as one ZIP at out.
func WriteSiteZip(buildDir, out string) error {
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
	writeErr := writeZipDir(zw, root, root, "")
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

func writeZipDir(zw *zip.Writer, root, dir, prefix string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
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
				if err := writeZipDir(zw, root, resolved, name); err != nil {
					return err
				}
				continue
			}
			if !target.Mode().IsRegular() {
				continue
			}
			if err := writeZipFile(zw, resolved, name); err != nil {
				return err
			}
			continue
		}
		if info.IsDir() {
			if err := writeZipDir(zw, root, path, name); err != nil {
				return err
			}
			continue
		}
		if mode.IsRegular() {
			if err := writeZipFile(zw, path, name); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeZipFile(zw *zip.Writer, path, name string) error {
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
	_, copyErr := io.Copy(w, in)
	closeErr := in.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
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
