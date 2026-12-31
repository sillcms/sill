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
	h.uploadMu.Lock()
	defer h.uploadMu.Unlock()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return errors.New(ReasonNetlifyFailed)
	}
	defer func() { _ = root.Close() }()
	staging, err := os.MkdirTemp("", "sill-netlify-")
	if err != nil {
		return errors.New(ReasonNetlifyFailed)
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
			return errors.New("Netlify cannot upload file paths containing # or ?.")
		}
		if !entry.Type().IsRegular() {
			return errors.New("Netlify uploads require regular files.")
		}
		f, e := root.Open(rel)
		if e != nil {
			return e
		}
		defer func() { _ = f.Close() }()
		var reader io.Reader = f
		if rel == "_redirects" {
			transformed, e := os.Create(filepath.Join(staging, "redirects"))
			if e != nil {
				return e
			}
			defer func() { _ = transformed.Close() }()
			if e := netlifyRedirects(f, transformed); e != nil {
				return e
			}
			if _, e := transformed.Seek(0, io.SeekStart); e != nil {
				return e
			}
			reader = transformed
		}
		digest := sha1.New()
		if _, e := io.Copy(digest, reader); e != nil {
			return e
		}
		sum := fmt.Sprintf("%x", digest.Sum(nil))
		files["/"+filepath.ToSlash(rel)] = sum
		if _, ok := paths[sum]; !ok {
			paths[sum] = rel
		}
		return nil
	})
	if err != nil {
		return withReason(ReasonNetlifyFailed, err)
	}
	if delay := h.lastStart.Add(20 * time.Second).Sub(h.Now()); delay > 0 {
		if err := h.Wait(ctx, delay); err != nil {
			return withReason(ReasonNetlifyTimedOut, errors.New(ReasonNetlifyTimedOut))
		}
	}
	if recheck != nil {
		c, err = recheck()
		if err != nil {
			return err
		}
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
	h.lastStart = h.Now()
	var d netlifyDeploy
	if err := h.request(ctx, c, http.MethodPost, "/sites/"+url.PathEscape(netlifySiteID(c))+"/deploys", bytes.NewReader(body), "application/json", &d); err != nil {
		return err
	}
	if d.ID == "" {
		return errors.New(ReasonNetlifyFailed)
	}
	deployPath := "/deploys/" + url.PathEscape(d.ID)
	if err := h.poll(ctx, c, deployPath, &d, false); err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, sum := range d.Required {
		if seen[sum] {
			continue
		}
		seen[sum] = true
		rel, ok := paths[sum]
		if !ok {
			return errors.New(ReasonNetlifyFailed)
		}
		var source *os.File
		if rel == "_redirects" {
			source, err = os.Open(filepath.Join(staging, "redirects"))
		} else {
			source, err = root.Open(rel)
		}
		if err != nil {
			return errors.New(ReasonNetlifyFailed)
		}
		// Snapshot a required file on disk before sending: the bytes sent must match
		// the manifest even if a build file changes during a network request.
		snapshot, err := os.Create(filepath.Join(staging, "upload"))
		if err != nil {
			_ = source.Close()
			return errors.New(ReasonNetlifyFailed)
		}
		hash := sha1.New()
		_, copyErr := io.Copy(io.MultiWriter(snapshot, hash), source)
		_ = source.Close()
		if copyErr != nil || fmt.Sprintf("%x", hash.Sum(nil)) != sum {
			_ = snapshot.Close()
			return errors.New("The Netlify build changed during upload.")
		}
		segments := strings.Split(filepath.ToSlash(rel), "/")
		for i := range segments {
			segments[i] = url.PathEscape(segments[i])
		}
		err = h.request(ctx, c, http.MethodPut, deployPath+"/files/"+strings.Join(segments, "/"), snapshot, "application/octet-stream", nil)
		_ = snapshot.Close()
		if err != nil {
			return err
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
		return withReason(ReasonNetlifyLocked, errors.New(ReasonNetlifyLocked))
	}
	return nil
}
func (h *NetlifyHost) poll(ctx context.Context, c HostCredentials, path string, d *netlifyDeploy, ready bool) error {
	for {
		if err := h.request(ctx, c, http.MethodGet, path, nil, "", d); err != nil {
			return err
		}
		switch d.State {
		case "error":
			return withReason(ReasonNetlifyFailed, errors.New(ReasonNetlifyFailed))
		case "ready":
			return nil
		case "prepared", "uploading", "uploaded", "processing", "processed":
			if !ready {
				return nil
			}
		}
		if err := h.Wait(ctx, time.Second); err != nil {
			return withReason(ReasonNetlifyTimedOut, errors.New(ReasonNetlifyTimedOut))
		}
	}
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
			source := strings.ReplaceAll(fields[0], "*", ":splat")
			if source != fields[1] && strings.TrimSuffix(source, "/") == strings.TrimSuffix(fields[1], "/") {
				continue
			}
			for i := 0; i < 2; i++ {
				// Preserve URL delimiters, existing escapes and redirect placeholders;
				// encode literal Unicode and characters not allowed in a URI.
				var encoded strings.Builder
				for _, b := range []byte(fields[i]) {
					if b >= 128 || b == '"' || b == '<' || b == '>' || b == '`' || b == '{' || b == '}' || b == '|' || b == '\\' || b == '^' {
						fmt.Fprintf(&encoded, "%%%02X", b)
					} else {
						encoded.WriteByte(b)
					}
				}
				fields[i] = encoded.String()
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
