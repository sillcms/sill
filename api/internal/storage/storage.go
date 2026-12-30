// Package storage provides host-independent media object storage.
package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

var (
	ErrNotFound = errors.New("storage object not found")
	ErrExists   = errors.New("storage object already exists")
)

// HasPendingSegment reports whether any segment of a decoded key or path is
// "pending" in any letter case. Such an object has not been checked, or is the
// old version of a replaced file, so nothing may serve or publish it. A store
// or gateway that folds case would otherwise serve it under another spelling.
func HasPendingSegment(key string) bool {
	for segment := range strings.SplitSeq(key, "/") {
		if strings.EqualFold(segment, "pending") {
			return true
		}
	}
	return false
}

type Driver interface {
	Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error
	Open(ctx context.Context, key string) (io.ReadCloser, error)
	Delete(ctx context.Context, key string) error
}

// Creator is a Driver that can store an object only where none exists. PutNew
// returns ErrExists otherwise, and leaves the existing object as it is, even
// when that one appears while PutNew runs.
type Creator interface {
	Driver
	PutNew(ctx context.Context, key string, r io.Reader, size int64, mime string) error
}

// ObjectReader is a storage object with the metadata a server needs for
// conditional responses. Open may return a reader without this interface.
type ObjectReader interface {
	io.ReadCloser
	Size() int64
	ETag() string
	LastModified() time.Time
}

// ObjectInfo describes one stored object without opening it.
type ObjectInfo struct {
	Key          string
	Size         int64
	ETag         string
	ContentType  string
	CacheControl string
	LastModified time.Time
}

// StatDriver is implemented by drivers that can stat an object.
type StatDriver interface {
	Stat(ctx context.Context, key string) (ObjectInfo, error)
}

// SignedPut is a browser upload signed for one object key.
type SignedPut struct {
	URL       string
	Method    string
	Headers   map[string]string
	ExpiresAt time.Time
}

// UploadSigner is implemented by drivers that can sign browser uploads. The
// signature binds the body to exactly size bytes.
type UploadSigner interface {
	PresignPut(ctx context.Context, key, mime string, size int64, expires time.Duration) (SignedPut, error)
}

// Copier is implemented by drivers where writing an object can take long and
// copying one inside the storage does not. The copy keeps from's metadata and
// replaces what to held.
type Copier interface {
	Copy(ctx context.Context, from, to string) error
}

// Lister is implemented by drivers that can list objects under a key prefix.
// Key in each result is relative to the driver, like the keys Put takes.
// Results are in key order and start after startAfter when it is not empty.
type Lister interface {
	List(ctx context.Context, prefix, startAfter string, max int) ([]ObjectInfo, error)
}

type Local struct{ root string }

func NewLocal(root string) (*Local, error) {
	if root == "" {
		root = "./data/media"
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return nil, err
	}
	return &Local{root: abs}, nil
}

func (l *Local) path(key string) (string, error) {
	if key == "" || filepath.IsAbs(key) || strings.ContainsRune(key, '\x00') {
		return "", errors.New("invalid storage key")
	}
	clean := filepath.Clean(filepath.FromSlash(key))
	if clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", errors.New("invalid storage key")
	}
	path := filepath.Join(l.root, clean)
	rel, err := filepath.Rel(l.root, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("invalid storage key")
	}
	return path, nil
}

func (l *Local) Put(ctx context.Context, key string, r io.Reader, size int64, _ string) error {
	return l.put(ctx, key, r, size, os.Rename)
}

func (l *Local) PutNew(ctx context.Context, key string, r io.Reader, size int64, _ string) error {
	err := l.put(ctx, key, r, size, os.Link) // unlike Rename, Link never replaces a file
	if errors.Is(err, os.ErrExist) {
		return ErrExists
	}
	return err
}

func (l *Local) put(ctx context.Context, key string, r io.Reader, size int64, finish func(tmp, path string) error) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".upload-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	written, copyErr := io.Copy(tmp, &contextReader{ctx: ctx, r: r})
	closeErr := tmp.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if size >= 0 && written != size {
		return errors.New("storage object size mismatch")
	}
	return finish(tmpName, path)
}

func (l *Local) Open(_ context.Context, key string) (io.ReadCloser, error) {
	path, err := l.path(key)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) || errors.Is(err, syscall.ENAMETOOLONG) ||
		err == nil && !info.Mode().IsRegular() ||
		strings.HasPrefix(filepath.Base(path), ".") {
		// Directories and unfinished uploads are not objects, and no object has a
		// name too long to store or a file as its folder.
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return &localObject{
		File: file, size: info.Size(),
		etag: fmt.Sprintf(`W/"%x-%x"`, info.Size(), info.ModTime().UnixNano()),
		last: info.ModTime(),
	}, nil
}

type localObject struct {
	*os.File
	size int64
	etag string
	last time.Time
}

func (o *localObject) Size() int64             { return o.size }
func (o *localObject) ETag() string            { return o.etag }
func (o *localObject) LastModified() time.Time { return o.last }

func (l *Local) Delete(_ context.Context, key string) error {
	path, err := l.path(key)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return ErrNotFound
	}
	return err
}

// List returns up to max objects under prefix, which must be a directory such as
// pending/, after startAfter.
func (l *Local) List(ctx context.Context, prefix, startAfter string, max int) ([]ObjectInfo, error) {
	dir, err := l.path(prefix)
	if err != nil {
		return nil, err
	}
	var out []ObjectInfo
	err = filepath.WalkDir(dir, func(path string, entry fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var info fs.FileInfo
		if err == nil && !entry.IsDir() {
			info, err = entry.Info()
		}
		if errors.Is(err, os.ErrNotExist) {
			return nil // nothing stored there yet, or deleted during the walk
		}
		if err != nil || info == nil || !info.Mode().IsRegular() || strings.HasPrefix(entry.Name(), ".") {
			return err // directories and unfinished uploads are not objects
		}
		rel, err := filepath.Rel(l.root, path)
		if err != nil {
			return err
		}
		if key := filepath.ToSlash(rel); key > startAfter {
			out = append(out, ObjectInfo{Key: key, Size: info.Size(), LastModified: info.ModTime()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	// The walk sorts each directory by itself, which is not the order of whole keys.
	slices.SortFunc(out, func(a, b ObjectInfo) int { return strings.Compare(a.Key, b.Key) })
	return out[:min(len(out), max)], nil
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

// Sniff reports a file's type from its bytes. Go's sniffer does not know AVIF,
// so its ISO media brand is checked here.
func Sniff(data []byte) string {
	if len(data) >= 12 && string(data[4:8]) == "ftyp" {
		switch string(data[8:12]) {
		case "avif", "avis":
			return "image/avif"
		}
	}
	return http.DetectContentType(data)
}
