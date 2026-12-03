package main

import (
	"context"
	"errors"
	"io"
)

// ErrNotFound is returned by a Store when an artifact does not exist.
var ErrNotFound = errors.New("artifact not found")

// Meta is the artifact metadata kept next to the bytes.
type Meta struct {
	Size     int64
	Duration string // x-artifact-duration
	Tag      string // x-artifact-tag
}

// Store is the artifact storage backend.
type Store interface {
	Get(ctx context.Context, key string) (io.ReadCloser, Meta, error)
	Head(ctx context.Context, key string) (Meta, error)
	Put(ctx context.Context, key string, body io.Reader, meta Meta) error
}
