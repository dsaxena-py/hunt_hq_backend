// Package files keeps uploaded files (resumes) in an S3-compatible bucket,
// such as DigitalOcean Spaces. The database stores only each file's key and URL.
package files

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// Config is the bucket to use. Endpoint is the S3 endpoint, e.g.
// https://blr1.digitaloceanspaces.com.
type Config struct {
	Endpoint  string
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
	// Transport is for tests (a stand-in server); nil uses the default.
	Transport http.RoundTripper
}

// Configured reports whether every required setting is present.
func (c Config) Configured() bool {
	return c.Endpoint != "" && c.Bucket != "" && c.AccessKey != "" && c.SecretKey != ""
}

// Store reads and writes files in the bucket. A nil *Store means no bucket
// is configured; callers then keep files in the database.
type Store struct {
	client *minio.Client
	bucket string
	base   string // URL of the bucket, without a trailing slash
}

// ErrUnavailable wraps every error from the bucket itself.
var ErrUnavailable = errors.New("file storage unavailable")

// ErrNotConfigured is returned when a file lives in the bucket but no bucket is set up.
var ErrNotConfigured = errors.New("file storage isn't configured (S3_* settings)")

// New connects to the bucket described by cfg.
func New(cfg Config) (*Store, error) {
	u, err := url.Parse(strings.TrimSpace(cfg.Endpoint))
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("S3_ENDPOINT must be a URL like https://blr1.digitaloceanspaces.com, got %q", cfg.Endpoint)
	}
	region := cfg.Region
	if region == "" {
		// DigitalOcean endpoints start with the region (blr1, nyc3, ...).
		region = "us-east-1"
		if first, _, ok := strings.Cut(u.Hostname(), "."); ok && strings.HasSuffix(u.Hostname(), ".digitaloceanspaces.com") {
			region = first
		}
	}
	client, err := minio.New(u.Host, &minio.Options{
		Creds:        credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, ""),
		Secure:       u.Scheme != "http",
		Region:       region,
		BucketLookup: minio.BucketLookupPath,
		Transport:    cfg.Transport,
	})
	if err != nil {
		return nil, err
	}
	return &Store{client: client, bucket: cfg.Bucket, base: u.Scheme + "://" + u.Host + "/" + cfg.Bucket}, nil
}

// Enabled reports whether a bucket is configured. Safe on nil.
func (s *Store) Enabled() bool { return s != nil }

// URL is the object's address in the bucket. The bucket is private, so it
// opens only with credentials; the app serves files through its own API.
func (s *Store) URL(key string) string {
	parts := strings.Split(key, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return s.base + "/" + strings.Join(parts, "/")
}

// Put stores data under key, private.
func (s *Store) Put(ctx context.Context, key, contentType string, data []byte) error {
	if s == nil {
		return ErrNotConfigured
	}
	_, err := s.client.PutObject(ctx, s.bucket, key, bytes.NewReader(data), int64(len(data)),
		minio.PutObjectOptions{ContentType: contentType, SendContentMd5: true})
	if err != nil {
		return fmt.Errorf("store %s: %w: %w", key, ErrUnavailable, err)
	}
	return nil
}

// Get reads the file stored under key.
func (s *Store) Get(ctx context.Context, key string) ([]byte, error) {
	if s == nil {
		return nil, ErrNotConfigured
	}
	obj, err := s.client.GetObject(ctx, s.bucket, key, minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("read %s: %w: %w", key, ErrUnavailable, err)
	}
	defer obj.Close()
	data, err := io.ReadAll(obj)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w: %w", key, ErrUnavailable, err)
	}
	return data, nil
}

// Delete removes the file under key. A missing file is not an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	if s == nil || key == "" {
		return nil
	}
	if err := s.client.RemoveObject(ctx, s.bucket, key, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("delete %s: %w: %w", key, ErrUnavailable, err)
	}
	return nil
}

// DeletePrefix removes every file whose key starts with prefix.
func (s *Store) DeletePrefix(ctx context.Context, prefix string) error {
	if s == nil {
		return nil
	}
	for obj := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if obj.Err != nil {
			return fmt.Errorf("list %s: %w: %w", prefix, ErrUnavailable, obj.Err)
		}
		if err := s.Delete(ctx, obj.Key); err != nil {
			return err
		}
	}
	return nil
}
