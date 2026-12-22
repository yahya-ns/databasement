package engine

import (
	"compress/gzip"
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/klauspost/compress/zstd"

	"databasement/internal/model"
)

// compressFile compresses src into dst using kind and level. For encrypted
// archives, key is the 7-Zip password.
func (e *Engine) compressFile(ctx context.Context, src, dst string, kind model.CompressionType, level int, key string) error {
	if kind == model.CompressionEncrypted {
		return e.compressEncrypted(ctx, src, dst, level, key)
	}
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

// decompressFile decompresses src into dst using kind. For encrypted archives,
// key is the 7-Zip password.
func (e *Engine) decompressFile(ctx context.Context, src, dst string, kind model.CompressionType, key string) error {
	if kind == model.CompressionEncrypted {
		return e.decompressEncrypted(ctx, src, dst, key)
	}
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

func (e *Engine) sevenZipBinary() (string, error) {
	bin, err := findClient(e, "DATABASEMENT_7Z", "7z", "7zz", "7za")
	if err != nil {
		return "", fmt.Errorf("7-Zip is required for encrypted backups: %w", err)
	}
	return bin, nil
}

func redactPassword(message, key string) string {
	if key == "" {
		return message
	}
	return strings.ReplaceAll(message, key, "***")
}

func requireEncryptionKey(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("backup encryption key is not configured (set DATABASEMENT_BACKUP_ENCRYPTION_KEY or DATABASEMENT_APP_KEY)")
	}
	return key, nil
}

func (e *Engine) compressEncrypted(ctx context.Context, src, dst string, level int, key string) error {
	key, err := requireEncryptionKey(key)
	if err != nil {
		return err
	}
	bin, err := e.sevenZipBinary()
	if err != nil {
		return err
	}
	if level < 1 {
		level = 1
	} else if level > model.CompressionEncrypted.MaxLevel() {
		level = model.CompressionEncrypted.MaxLevel()
	}
	_ = os.Remove(dst)
	args := []string{
		"a", "-t7z", "-mx=" + strconv.Itoa(level), "-mhe=on", "-mmt=on", "-bd", "-y",
		"-p" + key, dst, src,
	}
	if err := e.run(ctx, bin, args, nil, nil, nil); err != nil {
		_ = os.Remove(dst)
		return fmt.Errorf("encrypted compression failed: %s", redactPassword(err.Error(), key))
	}
	info, err := os.Stat(dst)
	if err != nil || info.Size() == 0 {
		_ = os.Remove(dst)
		return fmt.Errorf("encrypted compression produced no archive")
	}
	return nil
}

func (e *Engine) decompressEncrypted(ctx context.Context, src, dst, key string) error {
	key, err := requireEncryptionKey(key)
	if err != nil {
		return err
	}
	bin, err := e.sevenZipBinary()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(dst), ".databasement-extract-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	args := []string{"x", "-y", "-o" + dir, "-mmt=on", "-bd", "-p" + key, src}
	if err := e.run(ctx, bin, args, nil, nil, nil); err != nil {
		return fmt.Errorf("failed to decrypt archive (wrong encryption key or corrupted archive): %s", redactPassword(err.Error(), key))
	}
	var files []string
	if err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if !d.IsDir() {
			files = append(files, path)
		}
		return nil
	}); err != nil {
		return err
	}
	if len(files) == 0 {
		return fmt.Errorf("decompression failed: output file not found")
	}
	if len(files) > 1 {
		return fmt.Errorf("decompression failed: encrypted archive contains multiple files")
	}
	_ = os.Remove(dst)
	if err := os.Rename(files[0], dst); err == nil {
		return nil
	}
	// Fall back to copying when the temp directory and dst are on different volumes.
	in, err := os.Open(files[0])
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return out.Close()
}
