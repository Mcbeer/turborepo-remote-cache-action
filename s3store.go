package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	smithyhttp "github.com/aws/smithy-go/transport/http"
)

// S3Store stores artifacts as S3 objects.
type S3Store struct {
	client *s3.Client
	bucket string
}

func (s *S3Store) Get(ctx context.Context, key string) (io.ReadCloser, Meta, error) {
	out, err := s.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return nil, Meta{}, mapErr(err)
	}
	return out.Body, toMeta(out.ContentLength, out.Metadata), nil
}

func (s *S3Store) Head(ctx context.Context, key string) (Meta, error) {
	out, err := s.client.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &s.bucket, Key: &key})
	if err != nil {
		return Meta{}, mapErr(err)
	}
	return toMeta(out.ContentLength, out.Metadata), nil
}

// Put streams body to S3. meta.Size must be the exact body length.
func (s *S3Store) Put(ctx context.Context, key string, body io.Reader, meta Meta) error {
	md := map[string]string{}
	if meta.Duration != "" {
		md["duration"] = meta.Duration
	}
	if meta.Tag != "" {
		md["tag"] = meta.Tag
	}
	_, err := s.client.PutObject(ctx, &s3.PutObjectInput{
		Bucket:        &s.bucket,
		Key:           &key,
		Body:          body,
		ContentLength: aws.Int64(meta.Size),
		ContentType:   aws.String("application/octet-stream"),
		Metadata:      md,
	})
	return err
}

func toMeta(size *int64, md map[string]string) Meta {
	return Meta{Size: aws.ToInt64(size), Duration: md["duration"], Tag: md["tag"]}
}

func mapErr(err error) error {
	var re *smithyhttp.ResponseError
	if errors.As(err, &re) {
		switch re.HTTPStatusCode() {
		case http.StatusNotFound:
			return ErrNotFound
		case http.StatusForbidden:
			// Not a miss: S3 returns 403 for a missing key when s3:ListBucket is not granted.
			return fmt.Errorf("s3 access denied (check s3:GetObject and s3:ListBucket): %w", err)
		}
	}
	return err
}
