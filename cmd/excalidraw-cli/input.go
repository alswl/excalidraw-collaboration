package main

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"
)

type inputResult[T any] struct {
	value T
	err   error
}

// Stdin inherited from a pipe or terminal is not always pollable. The CLI
// can stop waiting on a signal even when the producer keeps it open.
func readInput[T any](ctx context.Context, source string, ownerOnly bool, read func(io.Reader) (T, error)) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	done := make(chan inputResult[T], 1)
	go func() {
		value, err := readInputFile(source, ownerOnly, read)
		done <- inputResult[T]{value, err}
	}()
	select {
	case result := <-done:
		if err := ctx.Err(); err != nil {
			return zero, err
		}
		return result.value, result.err
	case <-ctx.Done():
		return zero, ctx.Err()
	}
}

func readInputFile[T any](source string, ownerOnly bool, read func(io.Reader) (T, error)) (T, error) {
	if source == "-" {
		return read(os.Stdin)
	}
	var zero T
	if ownerOnly {
		info, err := os.Stat(source)
		if err != nil || !ownerFile(info) {
			return zero, errors.New("invitation permissions")
		}
	}
	file, err := os.Open(source)
	if err != nil {
		return zero, err
	}
	defer func() { _ = file.Close() }()
	if ownerOnly {
		info, err := file.Stat()
		if err != nil || !ownerFile(info) {
			return zero, errors.New("invitation permissions")
		}
	}
	return read(file)
}

func ownerFile(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&0077 == 0
}

func readCommandJSON[T any](ctx context.Context, source string) (T, error) {
	return readInput(ctx, source, false, func(reader io.Reader) (T, error) {
		var value T
		err := readJSON(reader, &value)
		return value, err
	})
}

func readInvite(ctx context.Context, path string) (string, error) {
	return readInput(ctx, path, true, func(reader io.Reader) (string, error) {
		data, err := io.ReadAll(io.LimitReader(reader, 4097))
		defer clear(data)
		if err != nil || len(data) > 4096 {
			return "", errors.New("invalid invitation size")
		}
		return strings.TrimSpace(string(data)), nil
	})
}
