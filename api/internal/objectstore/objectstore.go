// Package objectstore keeps files in an S3-compatible object store. It is the
// only code that knows the store speaks S3, so the store can be swapped.
package objectstore

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/feature/s3/manager"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
)

// Settings says where the store is and how to sign requests to it.
type Settings struct {
	Endpoint  string // such as http://objectstore:8333
	Region    string
	Bucket    string
	AccessKey string
	SecretKey string
}

// Store reads and writes objects in one bucket.
type Store struct {
	client   *s3.Client
	uploader *manager.Uploader
	bucket   string
}

// New builds a Store. It does not contact the object store yet.
func New(settings Settings) *Store {
	client := s3.New(s3.Options{
		Region:      settings.Region,
		Credentials: credentials.NewStaticCredentialsProvider(settings.AccessKey, settings.SecretKey, ""),
		// Our own endpoint in place of the public cloud one.
		BaseEndpoint: aws.String(settings.Endpoint),
		// Address buckets as http://host/bucket/key. The default,
		// http://bucket.host/key, needs a DNS name per bucket.
		UsePathStyle: true,
		// Only add the newer request checksums when an operation requires
		// them. Self-hosted stores do not all accept them on every request.
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return &Store{
		client: client,
		// The uploader accepts a stream of unknown length: it reads it in
		// parts and sends them, so a file is never held whole in memory
		// beyond one part.
		uploader: manager.NewUploader(client),
		bucket:   settings.Bucket,
	}
}

// EnsureBucket creates the bucket if it does not exist yet.
func (s *Store) EnsureBucket(ctx context.Context) error {
	_, err := s.client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(s.bucket)})
	if err == nil {
		return nil
	}
	_, err = s.client.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: aws.String(s.bucket)})
	if err != nil {
		// GO (errors.As): where errors.Is asks "is it this exact error?",
		// errors.As asks "is it an error of this TYPE?" and, if so, fills the
		// variable so we can use it. Two API instances starting together may
		// both try to create the bucket; the loser gets this error, and that
		// is fine.
		var exists *types.BucketAlreadyOwnedByYou
		if errors.As(err, &exists) {
			return nil
		}
		return fmt.Errorf("create bucket %s: %w", s.bucket, err)
	}
	return nil
}

// Put stores everything read from body under key, replacing what was there.
func (s *Store) Put(ctx context.Context, key string, body io.Reader) error {
	_, err := s.uploader.Upload(ctx, &s3.PutObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
		Body:   body,
	})
	if err != nil {
		return fmt.Errorf("put object %s: %w", key, err)
	}
	return nil
}

// ErrNotFound is returned by Get when no object exists under the key.
var ErrNotFound = errors.New("no such object")

// Get opens the object under key for reading. The caller must Close it.
//
// The body is a stream: nothing is loaded into memory until it is read, so a
// caller that only wants the beginning can stop early.
func (s *Store) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		// "It is not there" is an answer some callers handle (a file that
		// was already delivered and deleted); anything else is a failure.
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey" {
			return nil, fmt.Errorf("get object %s: %w", key, ErrNotFound)
		}
		return nil, fmt.Errorf("get object %s: %w", key, err)
	}
	return out.Body, nil
}

// Delete makes sure no object exists under key. Deleting a missing object is
// not an error.
//
// IDEMPOTENCY: an operation is idempotent when doing it twice leaves the same
// result as doing it once. "Make sure X is gone" is idempotent; "remove X,
// and complain if it was not there" is not. The purge depends on the first
// kind: after a crash it runs again from the top, and must not trip over the
// objects it already deleted.
//
// Most S3-compatible stores answer 204 whether or not the object existed. Some
// answer 404 NoSuchKey. Both mean the goal is reached. Anything else (access
// denied, no such bucket, a timeout) means we do NOT know that the object is
// gone, and stays an error.
func (s *Store) Delete(ctx context.Context, key string) error {
	_, err := s.client.DeleteObject(ctx, &s3.DeleteObjectInput{
		Bucket: aws.String(s.bucket),
		Key:    aws.String(key),
	})
	if err != nil {
		// smithy.APIError is the interface every error answer of the store
		// satisfies; ErrorCode is the <Code> of its XML body.
		var apiErr smithy.APIError
		if errors.As(err, &apiErr) && apiErr.ErrorCode() == "NoSuchKey" {
			return nil
		}
		return fmt.Errorf("delete object %s: %w", key, err)
	}
	return nil
}
