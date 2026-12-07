package main

import (
	"context"
	"errors"
	"fmt"

	"gocms/api/internal/config"
	"gocms/api/internal/storage"
)

func newMediaDriver(cfg config.Config) (storage.Driver, error) {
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

type bucketChecker interface {
	BucketExists(ctx context.Context) (bool, error)
}

func mediaBucketProblem(ctx context.Context, driver storage.Driver) error {
	checker, ok := driver.(bucketChecker)
	if !ok {
		return nil
	}
	exists, err := checker.BucketExists(ctx)
	if err != nil {
		return err
	}
	if !exists {
		return errors.New("bucket does not exist")
	}
	return nil
}
