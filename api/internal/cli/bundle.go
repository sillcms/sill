package cli

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"

	"gocms/api/internal/config"
	"gocms/api/internal/content"
	"gocms/api/internal/deploy"
	"gocms/api/internal/exports"
	"gocms/api/internal/media"
	"gocms/api/internal/storage"
	"gocms/api/internal/webhooks"
)

// Bundle imports cap decompression work and directory scans. Individual media
// files still use the site's upload size limit.
const (
	maxBundleFiles = 10000
	maxBundleBytes = int64(4) << 30
)

// maxBundleTextBytes limits the files that are held in memory whole.
var maxBundleTextBytes = map[string]int64{
	"manifest.json": 4 << 20, // one of maxBundleFiles files takes about 3 MB
	"media.jsonl":   64 << 20,
	"entries.jsonl": 256 << 20,
}

type bundleMember struct {
	Path string
	Size int64
}

type bundleSource interface {
	Members() []bundleMember
	Open(path string) (io.ReadCloser, error)
	Close() error
}

type directoryBundle struct {
	root    *os.Root
	members []bundleMember
}

func openBundleSource(name string) (bundleSource, error) {
	info, err := os.Lstat(name)
	if err != nil {
		return nil, fmt.Errorf("open bundle: %w", err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, errors.New("open bundle: symlinks are not accepted")
	}
	if info.IsDir() {
		return openDirectoryBundle(name)
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("open bundle: not a regular file or directory")
	}
	return openZipBundle(name)
}

func openDirectoryBundle(dir string) (bundleSource, error) {
	members := []bundleMember{}
	err := filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == dir {
			return nil
		}
		rel, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		p := filepath.ToSlash(rel)
		if !validBundlePath(p) {
			return fmt.Errorf("bundle path %q is not a safe relative path", p)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("bundle path %q is a symlink", p)
		}
		if entry.IsDir() {
			return nil
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("bundle path %q is not a regular file", p)
		}
		members = append(members, bundleMember{Path: p, Size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, fmt.Errorf("open bundle directory: %w", err)
	}
	return &directoryBundle{root: root, members: members}, nil
}

func (b *directoryBundle) Members() []bundleMember { return b.members }

func (b *directoryBundle) Open(name string) (io.ReadCloser, error) {
	return b.root.Open(filepath.FromSlash(name))
}

func (b *directoryBundle) Close() error { return b.root.Close() }

type zipBundle struct {
	file    *os.File
	files   map[string]*zip.File
	members []bundleMember
}

func openZipBundle(name string) (bundleSource, error) {
	file, err := os.Open(name)
	if err != nil {
		return nil, fmt.Errorf("open bundle: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("read bundle: %w", err)
	}
	zr, err := zip.NewReader(file, info.Size())
	if err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("read bundle zip: %w", err)
	}
	b := &zipBundle{file: file, files: map[string]*zip.File{}}
	for _, f := range zr.File {
		if !validBundlePath(f.Name) {
			_ = b.Close()
			return nil, fmt.Errorf("bundle path %q is not a safe relative path", f.Name)
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			_ = b.Close()
			return nil, fmt.Errorf("bundle path %q is a symlink", f.Name)
		}
		if !mode.IsRegular() {
			_ = b.Close()
			return nil, fmt.Errorf("bundle path %q is not a regular file", f.Name)
		}
		if _, exists := b.files[f.Name]; exists {
			_ = b.Close()
			return nil, fmt.Errorf("bundle path %q is repeated", f.Name)
		}
		b.files[f.Name] = f
		b.members = append(b.members, bundleMember{Path: f.Name, Size: int64(f.UncompressedSize64)})
	}
	return b, nil
}

func (b *zipBundle) Members() []bundleMember { return b.members }

func (b *zipBundle) Open(name string) (io.ReadCloser, error) {
	f, ok := b.files[name]
	if !ok {
		return nil, fmt.Errorf("bundle file %q is missing", name)
	}
	return f.Open()
}

func (b *zipBundle) Close() error { return b.file.Close() }

func validBundlePath(name string) bool {
	if name == "" || path.IsAbs(name) || !utf8.ValidString(name) || strings.ContainsAny(name, "\\\x00") {
		return false
	}
	for _, r := range name {
		if r < 32 || r == 127 {
			return false
		}
	}
	for _, part := range strings.Split(name, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
	}
	return true
}

func validMediaKey(key string) bool {
	// A key is part of its public URL unescaped, so the characters content
	// validation refuses there cannot name an imported file either.
	return validBundlePath(key) && !strings.ContainsAny(key, "?#%")
}

func bundlePathAllowed(name string) bool {
	if name == "entries.jsonl" || name == "media.jsonl" {
		return true
	}
	key, ok := strings.CutPrefix(name, "media/")
	return ok && validMediaKey(key)
}

type verifiedMedia struct {
	item media.ImportItem
	file exports.ManifestFile
}

type verifiedBundle struct {
	source              bundleSource
	entries             []content.ImportEntry
	media               []verifiedMedia
	maxUpload           int64
	siteURL             string
	defaultLang         string
	defaultShareImageID *uuid.UUID
	siteIconID          *uuid.UUID
}

func verifyBundle(source bundleSource, maxUpload int64) (*verifiedBundle, error) {
	members := source.Members()
	if len(members) > maxBundleFiles {
		return nil, fmt.Errorf("bundle has %d files, over the limit of %d", len(members), maxBundleFiles)
	}
	actual := make(map[string]int64, len(members))
	var total int64
	for _, member := range members {
		if !bundlePathAllowed(member.Path) && member.Path != "manifest.json" {
			return nil, fmt.Errorf("bundle path %q is not part of a JSON export bundle", member.Path)
		}
		if member.Size < 0 {
			return nil, fmt.Errorf("bundle file %q has an invalid size", member.Path)
		}
		if limit, ok := maxBundleTextBytes[member.Path]; ok && member.Size > limit {
			return nil, fmt.Errorf("bundle file %s is %d bytes, over the limit of %d", member.Path, member.Size, limit)
		}
		if member.Size > maxBundleBytes-total {
			return nil, fmt.Errorf("bundle uncompresses to more than %d bytes", maxBundleBytes)
		}
		total += member.Size
		actual[member.Path] = member.Size
	}
	if _, ok := actual["manifest.json"]; !ok {
		return nil, errors.New("bundle has no manifest.json")
	}
	manifest, err := readBundleManifest(source)
	if err != nil {
		return nil, err
	}
	if manifest.Format != "json" {
		return nil, fmt.Errorf("bundle format %.40q is not json", manifest.Format)
	}
	if manifest.Entries < 0 {
		return nil, errors.New("manifest entries count is negative")
	}
	listed := make(map[string]exports.ManifestFile, len(manifest.Files))
	for _, file := range manifest.Files {
		if !validBundlePath(file.Path) || !bundlePathAllowed(file.Path) {
			return nil, fmt.Errorf("manifest path %q is not part of a JSON export bundle", file.Path)
		}
		if file.Size < 0 {
			return nil, fmt.Errorf("manifest path %q has a negative size", file.Path)
		}
		if len(file.SHA256) != 64 || file.SHA256 != strings.ToLower(file.SHA256) {
			return nil, fmt.Errorf("manifest path %q has an invalid SHA-256", file.Path)
		}
		if _, err := hex.DecodeString(file.SHA256); err != nil {
			return nil, fmt.Errorf("manifest path %q has an invalid SHA-256", file.Path)
		}
		if _, repeated := listed[file.Path]; repeated {
			return nil, fmt.Errorf("manifest path %q is repeated", file.Path)
		}
		listed[file.Path] = file
	}
	for name := range actual {
		if name == "manifest.json" {
			continue
		}
		if _, ok := listed[name]; !ok {
			return nil, fmt.Errorf("bundle file %q is not in the manifest", name)
		}
	}
	if len(listed) != len(actual)-1 {
		return nil, errors.New("manifest does not list every bundle file")
	}
	for name := range listed {
		if _, ok := actual[name]; !ok {
			return nil, fmt.Errorf("manifest file %q is not in the bundle", name)
		}
	}

	entriesFile, ok := listed["entries.jsonl"]
	if !ok {
		return nil, errors.New("bundle has no entries.jsonl")
	}
	data, err := readBundleFile(source, entriesFile)
	if err != nil {
		return nil, err
	}
	entries, err := parseImportEntries(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("entries.jsonl: %w", err)
	}
	if len(entries) != manifest.Entries {
		return nil, fmt.Errorf("manifest says %d entries, entries.jsonl holds %d", manifest.Entries, len(entries))
	}

	mediaFile, ok := listed["media.jsonl"]
	if !ok {
		return nil, errors.New("bundle has no media.jsonl")
	}
	if data, err = readBundleFile(source, mediaFile); err != nil {
		return nil, err
	}
	rows, err := parseBundleMedia(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("media.jsonl: %w", err)
	}
	mediaFiles, err := prepareBundleMedia(source, rows, listed, maxUpload)
	if err != nil {
		return nil, err
	}
	if err := checkBundleMediaSettings(manifest.DefaultShareImageID, manifest.SiteIconID, mediaFiles); err != nil {
		return nil, err
	}
	return &verifiedBundle{
		source: source, entries: entries, media: mediaFiles, maxUpload: maxUpload,
		siteURL: manifest.SiteURL, defaultLang: manifest.DefaultLang,
		defaultShareImageID: manifest.DefaultShareImageID, siteIconID: manifest.SiteIconID,
	}, nil
}

// checkBundleMediaSettings applies the settings form's media rules to the
// files a bundle says those settings choose.
func checkBundleMediaSettings(shareImage, siteIcon *uuid.UUID, files []verifiedMedia) error {
	byID := make(map[uuid.UUID]verifiedMedia, len(files))
	for _, file := range files {
		byID[file.item.ID] = file
	}
	if shareImage != nil {
		file, ok := byID[*shareImage]
		if !ok {
			return fmt.Errorf("manifest default_share_image_id names media %s that is not in the bundle", *shareImage)
		}
		if !strings.HasPrefix(file.item.Upload.MIME, "image/") {
			return fmt.Errorf("manifest default_share_image_id names media %s, which is not an image", *shareImage)
		}
	}
	if siteIcon != nil {
		file, ok := byID[*siteIcon]
		if !ok {
			return fmt.Errorf("manifest site_icon_id names media %s that is not in the bundle", *siteIcon)
		}
		upload := file.item.Upload
		if upload.MIME != "image/png" || upload.Width == nil || upload.Height == nil || *upload.Width != *upload.Height || *upload.Width < 512 {
			return fmt.Errorf("manifest site_icon_id names media %s, which is not a square PNG of at least 512 pixels", *siteIcon)
		}
	}
	return nil
}

func readBundleManifest(source bundleSource) (exports.Manifest, error) {
	r, err := source.Open("manifest.json")
	if err != nil {
		return exports.Manifest{}, err
	}
	defer func() { _ = r.Close() }()
	decoder := json.NewDecoder(r)
	decoder.DisallowUnknownFields()
	var manifest exports.Manifest
	if err := decoder.Decode(&manifest); err != nil {
		return exports.Manifest{}, fmt.Errorf("read manifest.json: %w", err)
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return exports.Manifest{}, errors.New("manifest.json must contain one JSON object")
	}
	return manifest, nil
}

// readBundleFile returns the bytes of file once they match the manifest. A
// file in a directory can change between two reads, so callers use these bytes
// and never open the file again without checking it again.
func readBundleFile(source bundleSource, file exports.ManifestFile) ([]byte, error) {
	r, err := source.Open(file.Path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", file.Path, err)
	}
	defer func() { _ = r.Close() }()
	data, err := io.ReadAll(io.LimitReader(r, file.Size+1))
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", file.Path, err)
	}
	if size := int64(len(data)); size != file.Size {
		return nil, fmt.Errorf("%s is %d bytes, manifest says %d", file.Path, size, file.Size)
	}
	if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != file.SHA256 {
		return nil, fmt.Errorf("%s does not match the SHA-256 in the manifest", file.Path)
	}
	return data, nil
}

func readBundleMedia(source bundleSource, id uuid.UUID, file exports.ManifestFile, maxUpload int64) (media.PreparedUpload, error) {
	if file.Size > maxUpload {
		return media.PreparedUpload{}, fmt.Errorf("media %s: file is too large", id)
	}
	data, err := readBundleFile(source, file)
	if err != nil {
		return media.PreparedUpload{}, err
	}
	upload, err := media.PrepareUpload(bytes.NewReader(data), maxUpload)
	if err != nil {
		return media.PreparedUpload{}, fmt.Errorf("media %s: %w", id, err)
	}
	return upload, nil
}

func parseBundleMedia(input io.Reader) ([]media.BundleMedia, error) {
	reader := bufio.NewReader(input)
	var rows []media.BundleMedia
	for lineNumber := 1; ; lineNumber++ {
		line, readErr := reader.ReadBytes('\n')
		if len(line) != 0 {
			if len(bytes.TrimSpace(line)) == 0 {
				return rows, fmt.Errorf("line %d: empty line", lineNumber)
			}
			decoder := json.NewDecoder(bytes.NewReader(line))
			decoder.DisallowUnknownFields()
			var row media.BundleMedia
			if err := decoder.Decode(&row); err != nil {
				return rows, fmt.Errorf("line %d: invalid JSON: %w", lineNumber, err)
			}
			var extra any
			if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
				return rows, fmt.Errorf("line %d: line must contain one JSON object", lineNumber)
			}
			rows = append(rows, row)
			if len(rows) > maxBundleFiles {
				return rows, fmt.Errorf("more than %d media rows", maxBundleFiles)
			}
		}
		if errors.Is(readErr, io.EOF) {
			return rows, nil
		}
		if readErr != nil {
			return rows, fmt.Errorf("read media rows: %w", readErr)
		}
	}
}

func prepareBundleMedia(source bundleSource, rows []media.BundleMedia, listed map[string]exports.ManifestFile, maxUpload int64) ([]verifiedMedia, error) {
	out := make([]verifiedMedia, 0, len(rows))
	ids := map[uuid.UUID]bool{}
	keys := map[string]bool{}
	mediaPaths := map[string]bool{}
	for _, row := range rows {
		if row.ID == uuid.Nil {
			return nil, errors.New("media.jsonl row has no id")
		}
		key := bundleMediaKey(row, listed)
		if key == "" {
			return nil, fmt.Errorf("media %s does not name its storage key", row.ID)
		}
		if !validMediaKey(key) {
			return nil, fmt.Errorf("media %s storage key %q is not a safe relative path", row.ID, key)
		}
		mediaPath := "media/" + key
		file, ok := listed[mediaPath]
		if !ok {
			return nil, fmt.Errorf("media %s file %q is not in the manifest", row.ID, mediaPath)
		}
		if file.MediaID != nil && *file.MediaID != row.ID {
			return nil, fmt.Errorf("media %s file %q is listed for another media id", row.ID, mediaPath)
		}
		if ids[row.ID] {
			return nil, fmt.Errorf("media id %s is repeated in media.jsonl", row.ID)
		}
		if keys[key] {
			return nil, fmt.Errorf("media storage key %q is repeated in media.jsonl", key)
		}
		ids[row.ID] = true
		keys[key] = true
		mediaPaths[mediaPath] = true

		upload, err := readBundleMedia(source, row.ID, file, maxUpload)
		if err != nil {
			return nil, err
		}
		item := media.ImportItem{
			ID: row.ID, StorageKey: key, Filename: row.Filename, Alt: strings.TrimSpace(row.Alt), Caption: strings.TrimSpace(row.Caption),
			CreatedAt: row.CreatedAt, FocalX: row.FocalX, FocalY: row.FocalY, Upload: upload.UploadMetadata,
			Texts: cleanImportTexts(row.Texts),
		}
		if err := media.ValidateImportItem(item); err != nil {
			return nil, fmt.Errorf("media %s: %w", row.ID, err)
		}
		out = append(out, verifiedMedia{item: item, file: file})
	}
	for name := range listed {
		if strings.HasPrefix(name, "media/") && !mediaPaths[name] {
			return nil, fmt.Errorf("bundle media file %q has no row in media.jsonl", name)
		}
	}
	return out, nil
}

func cleanImportTexts(texts []media.ImportText) []media.ImportText {
	out := make([]media.ImportText, 0, len(texts))
	for _, text := range texts {
		out = append(out, media.ImportText{Lang: strings.TrimSpace(text.Lang), Alt: strings.TrimSpace(text.Alt), Caption: strings.TrimSpace(text.Caption)})
	}
	return out
}

func bundleMediaKey(row media.BundleMedia, listed map[string]exports.ManifestFile) string {
	if row.StorageKey != "" {
		return row.StorageKey
	}
	for name, file := range listed {
		if strings.HasPrefix(name, "media/") && file.MediaID != nil && *file.MediaID == row.ID {
			return strings.TrimPrefix(name, "media/")
		}
	}
	if key, ok := strings.CutPrefix(row.URL, "/media/"); ok {
		return key
	}
	return ""
}

func importBundleCommand(opts entriesImportOptions, stdout, stderr io.Writer) error {
	cfg, err := config.Load()
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	maxUpload := int64(cfg.MediaMaxMB) << 20
	source, err := openBundleSource(opts.bundle)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()
	verified, err := verifyBundle(source, maxUpload)
	if err != nil {
		return err
	}
	if opts.dryRun {
		return writef(stdout, "validated %d entries and %d media files\n", len(verified.entries), len(verified.media))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	defer cancel()
	pool, contentStore, mediaStore, driver, notifier, err := openBundleStores(ctx, cfg)
	if err != nil {
		return err
	}
	defer pool.Close()
	return runVerifiedBundleImport(ctx, verified, pool, contentStore, mediaStore, driver, notifier, stdout, stderr)
}

func openBundleStores(ctx context.Context, cfg config.Config) (*pgxpool.Pool, *content.Store, *media.Store, storage.Creator, deploy.PublicChangeNotifier, error) {
	pool, err := openPool(ctx)
	if err != nil {
		return nil, nil, nil, nil, nil, err
	}
	jobs, err := river.NewClient[pgx.Tx](riverpgxv5.New(pool), &river.Config{})
	if err != nil {
		pool.Close()
		return nil, nil, nil, nil, nil, fmt.Errorf("river: %w", err)
	}
	driver, err := newCLIMediaDriver(cfg)
	if err != nil {
		pool.Close()
		return nil, nil, nil, nil, nil, err
	}
	notifier := deploy.NewNotifier(jobs, deploy.Settings{Debounce: 30 * time.Second})
	contentStore := content.NewStore(pool, notifier).WithEntryEvents(webhooks.NewNotifier(jobs, cfg.SiteURL))
	mediaStore := media.NewStore(pool, driver, notifier, nil)
	return pool, contentStore, mediaStore, driver, notifier, nil
}

func newCLIMediaDriver(cfg config.Config) (storage.Creator, error) {
	switch cfg.MediaDriver {
	case "local":
		return storage.NewLocal(cfg.MediaDir)
	case "s3":
		return storage.NewS3(storage.S3Config{
			Endpoint: cfg.MediaS3Endpoint, Region: cfg.MediaS3Region, Bucket: cfg.MediaS3Bucket,
			Prefix: cfg.MediaS3Prefix, AccessKeyID: cfg.MediaS3AccessKeyID,
			SecretAccessKey: string(cfg.MediaS3SecretAccessKey), PathStyle: cfg.MediaS3PathStyle,
			PublicURL: cfg.MediaPublicURL,
		})
	default:
		return nil, fmt.Errorf("unknown MEDIA_DRIVER %q", cfg.MediaDriver)
	}
}
