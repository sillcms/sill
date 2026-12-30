package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

const s3PartSize = 16 << 20

// s3CacheControl makes a public bucket's readers revalidate, because a media
// replace overwrites the object at the same key.
const s3CacheControl = "public, max-age=0, must-revalidate"

// S3Config configures one S3-compatible bucket.
type S3Config struct {
	Endpoint        string
	Region          string
	Bucket          string
	Prefix          string
	AccessKeyID     string
	SecretAccessKey string
	PathStyle       bool
	PublicURL       string
}

// S3 stores media objects in one S3-compatible bucket.
type S3 struct {
	client    *minio.Client
	bucket    string
	prefix    string
	publicURL string
}

// NewS3 creates a driver for one bucket. Endpoint may include an http or
// https scheme; an empty endpoint uses the AWS endpoint for Region.
func NewS3(cfg S3Config) (*S3, error) {
	if cfg.Bucket == "" {
		return nil, errors.New("MEDIA_S3_BUCKET is required when MEDIA_DRIVER=s3")
	}
	if cfg.AccessKeyID == "" {
		return nil, errors.New("MEDIA_S3_ACCESS_KEY_ID is required when MEDIA_DRIVER=s3")
	}
	if cfg.SecretAccessKey == "" {
		return nil, errors.New("MEDIA_S3_SECRET_ACCESS_KEY is required when MEDIA_DRIVER=s3")
	}
	if err := validateS3Prefix(cfg.Prefix); err != nil {
		return nil, err
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "us-east-1"
	}
	endpoint, secure, err := s3Endpoint(cfg.Endpoint, region)
	if err != nil {
		return nil, err
	}
	publicURL, err := cleanS3PublicURL(cfg.PublicURL)
	if err != nil {
		return nil, err
	}
	lookup := minio.BucketLookupAuto
	if cfg.PathStyle {
		lookup = minio.BucketLookupPath
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKeyID, cfg.SecretAccessKey, ""),
		Secure:       secure,
		Region:       region,
		BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("MEDIA_S3_ENDPOINT: %w", err)
	}
	return &S3{client: client, bucket: cfg.Bucket, prefix: cfg.Prefix, publicURL: publicURL}, nil
}

func s3Endpoint(raw, region string) (endpoint string, secure bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "s3." + region + ".amazonaws.com", true, nil
	}
	if !strings.Contains(raw, "://") {
		return raw, true, nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", false, errors.New("MEDIA_S3_ENDPOINT must be a host or an absolute http(s) URL")
	}
	if u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return "", false, errors.New("MEDIA_S3_ENDPOINT must not include credentials, a path, a query or a fragment")
	}
	return u.Host, u.Scheme == "https", nil
}

func cleanS3PublicURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("MEDIA_PUBLIC_URL must be an absolute http(s) URL without credentials, query or fragment")
	}
	return strings.TrimRight(raw, "/"), nil
}

func validateS3Prefix(prefix string) error {
	if prefix == "" {
		return nil
	}
	if strings.HasPrefix(prefix, "/") || strings.HasSuffix(prefix, "/") {
		return errors.New("MEDIA_S3_PREFIX must not have a leading or trailing slash")
	}
	if !validS3Key(prefix) {
		return errors.New("MEDIA_S3_PREFIX contains an invalid path segment")
	}
	return nil
}

func validS3Key(key string) bool {
	if key == "" || strings.ContainsRune(key, '\x00') || strings.ContainsRune(key, '\\') {
		return false
	}
	for _, part := range strings.Split(key, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if r < 32 || r == 127 {
				return false
			}
		}
	}
	return true
}

// ObjectKey returns the bucket key for a media key, including the configured prefix.
func (s *S3) ObjectKey(key string) (string, error) {
	if !validS3Key(key) {
		return "", errors.New("invalid storage key")
	}
	if s.prefix == "" {
		return key, nil
	}
	return s.prefix + "/" + key, nil
}

func (s *S3) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	return s.put(ctx, key, r, size, mime, false)
}

func (s *S3) PutNew(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	err := s.put(ctx, key, r, size, mime, true)
	if minio.ToErrorResponse(err).StatusCode == http.StatusPreconditionFailed {
		return ErrExists
	}
	return err
}

func (s *S3) put(ctx context.Context, key string, r io.Reader, size int64, mime string, onlyNew bool) error {
	object, err := s.ObjectKey(key)
	if err != nil {
		return err
	}
	opts := minio.PutObjectOptions{
		ContentType:  mime,
		CacheControl: s3CacheControl,
		PartSize:     s3PartSize,
	}
	// A public bucket host would otherwise render PDFs inline on its own origin.
	if mime == "application/pdf" {
		opts.ContentDisposition = "attachment"
	}
	if onlyNew {
		opts.SetMatchETagExcept("*")
		// The client leaves If-None-Match out of the request that finishes a
		// multipart upload, so that upload would replace an object.
		opts.DisableMultipart = true
	}
	_, err = s.client.PutObject(ctx, s.bucket, object, r, size, opts)
	return err
}

func (s *S3) Copy(ctx context.Context, from, to string) error {
	source, err := s.ObjectKey(from)
	if err != nil {
		return err
	}
	target, err := s.ObjectKey(to)
	if err != nil {
		return err
	}
	info, err := s.client.CopyObject(ctx, minio.CopyDestOptions{Bucket: s.bucket, Object: target},
		minio.CopySrcOptions{Bucket: s.bucket, Object: source})
	if err != nil {
		return s3Error(err)
	}
	// S3 can answer 200 and report a failed copy in the body, which the client
	// reads as a result without an ETag.
	// https://docs.aws.amazon.com/AmazonS3/latest/API/API_CopyObject.html
	if info.ETag == "" {
		return errors.New("the bucket did not confirm the copy")
	}
	return nil
}

func (s *S3) Open(ctx context.Context, key string) (io.ReadCloser, error) {
	object, err := s.ObjectKey(key)
	if err != nil {
		return nil, err
	}
	info, err := s.client.StatObject(ctx, s.bucket, object, minio.StatObjectOptions{})
	if err != nil {
		switch response := minio.ToErrorResponse(err); {
		case response.Code == minio.XMinioInvalidObjectName:
			return nil, ErrNotFound // no object can have this name
		case response.StatusCode == http.StatusForbidden:
			return nil, fmt.Errorf("the bucket refused the read; if the object is missing, the credentials may not list the bucket (s3:ListBucket): %w", err)
		}
		return nil, s3Error(err)
	}
	r, err := s.client.GetObject(ctx, s.bucket, object, minio.GetObjectOptions{})
	if err != nil {
		return nil, s3Error(err)
	}
	return &s3Object{ReadCloser: r, size: info.Size, etag: quoteETag(info.ETag), last: info.LastModified}, nil
}

func (s *S3) Delete(ctx context.Context, key string) error {
	object, err := s.ObjectKey(key)
	if err != nil {
		return err
	}
	return s3Error(s.client.RemoveObject(ctx, s.bucket, object, minio.RemoveObjectOptions{}))
}

// Stat returns object metadata, with a missing object mapped to ErrNotFound.
func (s *S3) Stat(ctx context.Context, key string) (ObjectInfo, error) {
	object, err := s.ObjectKey(key)
	if err != nil {
		return ObjectInfo{}, err
	}
	info, err := s.client.StatObject(ctx, s.bucket, object, minio.StatObjectOptions{})
	if err != nil {
		return ObjectInfo{}, s3Error(err)
	}
	return ObjectInfo{
		Size: info.Size, ETag: info.ETag, ContentType: info.ContentType,
		CacheControl: info.Metadata.Get("Cache-Control"), LastModified: info.LastModified,
	}, nil
}

// PresignPut signs one PUT upload with Content-Type and Content-Length included
// in the signature, so the bucket refuses a body of any other size.
func (s *S3) PresignPut(ctx context.Context, key, mime string, size int64, expires time.Duration) (SignedPut, error) {
	object, err := s.ObjectKey(key)
	if err != nil {
		return SignedPut{}, err
	}
	if size <= 0 {
		return SignedPut{}, errors.New("signed upload size must be positive")
	}
	header := http.Header{}
	header.Set("Content-Type", mime)
	header.Set("Content-Length", strconv.FormatInt(size, 10))
	u, err := s.client.PresignHeader(ctx, http.MethodPut, s.bucket, object, expires, nil, header)
	if err != nil {
		return SignedPut{}, err
	}
	return SignedPut{
		URL: u.String(), Method: http.MethodPut,
		Headers: map[string]string{"Content-Type": mime}, ExpiresAt: time.Now().UTC().Add(expires),
	}, nil
}

// List returns up to max objects whose keys start with prefix, after startAfter.
func (s *S3) List(ctx context.Context, prefix, startAfter string, max int) ([]ObjectInfo, error) {
	objectPrefix := prefix
	if s.prefix != "" {
		objectPrefix = s.prefix + "/" + prefix
		if startAfter != "" {
			startAfter = s.prefix + "/" + startAfter
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var out []ObjectInfo
	for object := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: objectPrefix, StartAfter: startAfter, Recursive: true}) {
		if object.Err != nil {
			return nil, object.Err
		}
		key := object.Key
		if s.prefix != "" {
			key = strings.TrimPrefix(key, s.prefix+"/")
		}
		out = append(out, ObjectInfo{Key: key, Size: object.Size, ETag: object.ETag, LastModified: object.LastModified})
		if len(out) >= max {
			break
		}
	}
	return out, nil
}

// BucketExists checks the bucket at startup. Scoped R2 tokens may not allow it.
func (s *S3) BucketExists(ctx context.Context) (bool, error) {
	return s.client.BucketExists(ctx, s.bucket)
}

// PublicURL returns the public object URL for a media key, or empty when the
// driver has no public URL or the key is invalid.
func (s *S3) PublicURL(key string) string {
	return PublicObjectURL(s.publicURL, s.prefix, key)
}

// PublicObjectURL returns the URL at which MEDIA_PUBLIC_URL serves the media
// key stored under prefix, or empty when publicURL is unset or invalid or the
// key is invalid.
func PublicObjectURL(publicURL, prefix, key string) string {
	publicURL, err := cleanS3PublicURL(publicURL)
	if err != nil || publicURL == "" || !validS3Key(key) {
		return ""
	}
	object := key
	if prefix != "" {
		object = prefix + "/" + key
	}
	u, err := url.Parse(publicURL)
	if err != nil {
		return ""
	}
	u.Path = strings.TrimSuffix(u.Path, "/") + "/" + object
	u.RawPath = ""
	return u.String()
}

func s3Error(err error) error {
	if err == nil {
		return nil
	}
	if minio.ToErrorResponse(err).Code == minio.NoSuchKey {
		return ErrNotFound
	}
	return err
}

func quoteETag(etag string) string {
	etag = strings.Trim(etag, `"`)
	if etag == "" {
		return ""
	}
	return `"` + etag + `"`
}

type s3Object struct {
	io.ReadCloser
	size int64
	etag string
	last time.Time
}

func (o *s3Object) Size() int64             { return o.size }
func (o *s3Object) ETag() string            { return o.etag }
func (o *s3Object) LastModified() time.Time { return o.last }
