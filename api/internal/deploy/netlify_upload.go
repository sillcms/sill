package deploy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type netlifyDeploy struct {
	ID       string   `json:"id"`
	State    string   `json:"state"`
	Required []string `json:"required"`
}

func (h *NetlifyHost) Upload(ctx context.Context, c HostCredentials, dir string) error {
	return h.upload(ctx, c, dir, nil)
}

func (h *NetlifyHost) upload(ctx context.Context, c HostCredentials, dir string, recheck func() (HostCredentials, error)) error {
	uploading := *h
	uploading.uploading = true
	h = &uploading
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errNetlifyFailed
	}
	defer func() { _ = root.Close() }()
	staging, err := os.MkdirTemp("", "sill-netlify-")
	if err != nil {
		return errNetlifyFailed
	}
	defer func() { _ = os.RemoveAll(staging) }()
	files := map[string]string{}
	paths := map[string]string{}
	err = filepath.WalkDir(dir, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, e := filepath.Rel(dir, path)
		if e != nil {
			return e
		}
		if strings.ContainsAny(rel, "#?") {
			return errors.New("netlify cannot upload file paths containing # or ?")
		}
		if !entry.Type().IsRegular() {
			return errors.New("netlify uploads require regular files")
		}
		sum, e := hashNetlifyFile(root, staging, rel)
		if e != nil {
			return e
		}
		files["/"+filepath.ToSlash(rel)] = sum
		if _, ok := paths[sum]; !ok {
			paths[sum] = rel
		}
		return nil
	})
	if err != nil {
		return withReason(ReasonNetlifyFailed, err)
	}
	if err := h.TestPublish(ctx, c); err != nil {
		return err
	}
	body, err := json.Marshal(struct {
		Files map[string]string `json:"files"`
		Async bool              `json:"async"`
	}{files, true})
	if err != nil {
		return err
	}
	if recheck != nil {
		c, err = recheck()
		if err != nil {
			return err
		}
	}
	var d netlifyDeploy
	if err := h.request(ctx, c, http.MethodPost, "/sites/"+url.PathEscape(netlifySiteID(c))+"/deploys", bytes.NewReader(body), "application/json", &d); err != nil {
		return err
	}
	if d.ID == "" {
		return errNetlifyFailed
	}
	deployPath := "/deploys/" + url.PathEscape(d.ID)
	if err := h.poll(ctx, c, deployPath, &d, false); err != nil {
		return err
	}
	for _, sum := range d.Required {
		if _, ok := paths[sum]; !ok {
			return errNetlifyFailed
		}
	}
	unique := make([]string, 0, len(d.Required))
	seen := map[string]bool{}
	for _, sum := range d.Required {
		if !seen[sum] {
			seen[sum] = true
			unique = append(unique, sum)
		}
	}
	for start := 0; start < len(unique); start += 3 {
		end := min(start+3, len(unique))
		errs := make(chan error, end-start)
		var uploads sync.WaitGroup
		for _, sum := range unique[start:end] {
			rel := paths[sum]
			uploads.Add(1)
			go func() {
				defer uploads.Done()
				errs <- h.uploadNetlifyFile(ctx, c, root, staging, deployPath, rel, sum)
			}()
		}
		uploads.Wait()
		close(errs)
		for err := range errs {
			if err != nil {
				return err
			}
		}
	}
	if err := h.poll(ctx, c, deployPath, &d, true); err != nil {
		return err
	}
	site, err := h.site(ctx, c)
	if err != nil {
		return err
	}
	if site.Published.ID != d.ID {
		return withReason(ReasonNetlifyLocked, errors.New("netlify published deploy differs"))
	}
	return nil
}

func hashNetlifyFile(root *os.Root, staging, rel string) (string, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	var reader io.Reader = f
	if rel == "_redirects" {
		transformed, err := os.Create(filepath.Join(staging, "redirects"))
		if err != nil {
			return "", err
		}
		defer func() { _ = transformed.Close() }()
		if err := netlifyRedirects(f, transformed); err != nil {
			return "", err
		}
		if _, err := transformed.Seek(0, io.SeekStart); err != nil {
			return "", err
		}
		reader = transformed
	}
	digest := sha1.New()
	if _, err := io.Copy(digest, reader); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", digest.Sum(nil)), nil
}

func (h *NetlifyHost) uploadNetlifyFile(ctx context.Context, c HostCredentials, root *os.Root, staging, deployPath, rel, sum string) error {
	var err error
	var source *os.File
	if rel == "_redirects" {
		source, err = os.Open(filepath.Join(staging, "redirects"))
	} else {
		source, err = root.Open(rel)
	}
	if err != nil {
		return errNetlifyFailed
	}
	// The bytes sent must match the manifest even when a build file changes
	// during a network request.
	snapshot, err := os.Create(filepath.Join(staging, sum))
	if err != nil {
		_ = source.Close()
		return errNetlifyFailed
	}
	defer func() { _ = os.Remove(snapshot.Name()) }()
	hash := sha1.New()
	_, copyErr := io.Copy(io.MultiWriter(snapshot, hash), source)
	_ = source.Close()
	if copyErr != nil || fmt.Sprintf("%x", hash.Sum(nil)) != sum {
		_ = snapshot.Close()
		return errors.New("netlify build changed during upload")
	}
	segments := strings.Split(filepath.ToSlash(rel), "/")
	for i := range segments {
		segments[i] = url.PathEscape(segments[i])
	}
	err = h.request(ctx, c, http.MethodPut, deployPath+"/files/"+strings.Join(segments, "/"), snapshot, "application/octet-stream", nil)
	_ = snapshot.Close()
	return err
}

func (h *NetlifyHost) poll(ctx context.Context, c HostCredentials, path string, d *netlifyDeploy, ready bool) error {
	for {
		if err := h.request(ctx, c, http.MethodGet, path, nil, "", d); err != nil {
			return err
		}
		switch d.State {
		case "error":
			return withReason(ReasonNetlifyFailed, errNetlifyFailed)
		case "ready":
			return nil
		case "prepared", "uploading", "uploaded", "processing", "processed":
			if !ready {
				return nil
			}
		}
		if err := h.Wait(ctx, time.Second); err != nil {
			return withReason(ReasonNetlifyTimedOut, errNetlifyTimeout)
		}
	}
}

func escapeNetlifyRedirectToken(token string) string {
	// Preserve URL delimiters, valid escapes and redirect placeholders; encode
	// literal Unicode and characters not allowed in a URI.
	var encoded strings.Builder
	for i := 0; i < len(token); i++ {
		b := token[i]
		validEscape := b == '%' && i+2 < len(token) && isHexDigit(token[i+1]) && isHexDigit(token[i+2])
		if !validEscape && (b >= 128 || b == '%' || b == '"' || b == '<' || b == '>' || b == '`' || b == '{' || b == '}' || b == '|' || b == '\\' || b == '^') {
			fmt.Fprintf(&encoded, "%%%02X", b)
		} else {
			encoded.WriteByte(b)
		}
	}
	return encoded.String()
}

// sameNetlifyPath reports whether two escaped paths differ at most by the last
// slash and the case of their escapes, which Netlify takes for one address.
func sameNetlifyPath(a, b string) bool {
	upper := func(path string) string {
		out := []byte(strings.TrimSuffix(path, "/"))
		for i := 0; i+2 < len(out); i++ {
			if out[i] == '%' {
				copy(out[i+1:i+3], bytes.ToUpper(out[i+1:i+3]))
			}
		}
		return string(out)
	}
	return upper(a) == upper(b)
}

func isHexDigit(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func netlifyRedirects(in io.Reader, out io.Writer) error {
	scanner := bufio.NewScanner(in)
	scanner.Buffer(make([]byte, 4096), 1<<20)
	fallback := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "# Import fallbacks:") {
			fallback = true
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && !strings.HasPrefix(strings.TrimSpace(line), "#") {
			for i := 0; i < 2; i++ {
				fields[i] = escapeNetlifyRedirectToken(fields[i])
			}
			source := strings.ReplaceAll(fields[0], "*", ":splat")
			if sameNetlifyPath(source, fields[1]) {
				continue
			}
			if fields[2] == "307" {
				fields[2] = "302"
			}
			if !fallback {
				fields[2] = strings.TrimSuffix(fields[2], "!") + "!"
			}
			line = strings.Join(fields, " ")
		}
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	return scanner.Err()
}
