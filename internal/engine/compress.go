package engine

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"

	"github.com/klauspost/compress/zstd"

	"databasement/internal/model"
)

// compressFile compresses src into dst using kind and level.
func compressFile(src, dst string, kind model.CompressionType, level int) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	switch kind {
	case model.CompressionGzip:
		zw, err := gzip.NewWriterLevel(out, level)
		if err != nil {
			return err
		}
		if _, err := io.Copy(zw, in); err != nil {
			zw.Close()
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
	case model.CompressionZstd:
		zw, err := zstd.NewWriter(out, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(level)))
		if err != nil {
			return err
		}
		if _, err := io.Copy(zw, in); err != nil {
			zw.Close()
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported compression type: %s", kind)
	}
	return out.Close()
}

// decompressFile decompresses src into dst using kind.
func decompressFile(src, dst string, kind model.CompressionType) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()

	switch kind {
	case model.CompressionGzip:
		zr, err := gzip.NewReader(in)
		if err != nil {
			return err
		}
		defer zr.Close()
		if _, err := io.Copy(out, zr); err != nil {
			return err
		}
	case model.CompressionZstd:
		zr, err := zstd.NewReader(in)
		if err != nil {
			return err
		}
		defer zr.Close()
		if _, err := io.Copy(out, zr); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported compression type: %s", kind)
	}
	return out.Close()
}
