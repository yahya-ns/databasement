package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	pathpkg "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// validateRemoteSQLitePath checks a POSIX path used as a remote SQLite
// database location over SFTP.
func validateRemoteSQLitePath(raw string) (string, error) {
	path := strings.TrimSpace(raw)
	if path == "" {
		return "", fmt.Errorf("SQLite database path is required")
	}
	if strings.HasPrefix(path, "-") {
		return "", fmt.Errorf("SQLite database path must not start with a dash")
	}
	if strings.ContainsRune(path, '\x00') {
		return "", fmt.Errorf("SQLite database path must not contain null bytes")
	}
	if strings.Contains(path, `\`) {
		return "", fmt.Errorf("SQLite database path must not contain backslashes")
	}
	for _, segment := range strings.Split(path, "/") {
		if segment == ".." {
			return "", fmt.Errorf("SQLite database path must not contain path traversal sequences (..)")
		}
	}
	return path, nil
}

type sqliteSFTP struct {
	client *sftp.Client
	ssh    *ssh.Client
}

func (c *sqliteSFTP) Close() {
	if c == nil {
		return
	}
	if c.client != nil {
		_ = c.client.Close()
	}
	if c.ssh != nil {
		_ = c.ssh.Close()
	}
}

func openSQLiteSFTP(ctx context.Context, cfg *SSHConfig) (*sqliteSFTP, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	port := cfg.Port
	if port <= 0 {
		port = 22
	}
	var auths []ssh.AuthMethod
	if cfg.Password != "" {
		auths = append(auths, ssh.Password(cfg.Password))
	}
	if cfg.PrivateKey != "" {
		signer, err := parseSftpPrivateKey(cfg.PrivateKey, "")
		if err != nil {
			return nil, err
		}
		auths = append(auths, ssh.PublicKeys(signer))
	}
	if len(auths) == 0 {
		return nil, fmt.Errorf("no SSH password or private key configured")
	}
	timeout := 15 * time.Second
	clientCfg := &ssh.ClientConfig{
		User:            cfg.Username,
		Auth:            auths,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(),
		Timeout:         timeout,
	}
	addr := net.JoinHostPort(cfg.Host, strconv.Itoa(port))
	dialer := net.Dialer{Timeout: timeout}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("connect to SSH server %s: %w", addr, err)
	}
	deadline := time.Now().Add(timeout)
	if ctxDeadline, ok := ctx.Deadline(); ok && ctxDeadline.Before(deadline) {
		deadline = ctxDeadline
	}
	if err := conn.SetDeadline(deadline); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ssh deadline: %w", err)
	}
	sshConn, chans, reqs, err := ssh.NewClientConn(conn, addr, clientCfg)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("SSH handshake: %w", err)
	}
	if err := conn.SetDeadline(time.Time{}); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("ssh deadline: %w", err)
	}
	sshClient := ssh.NewClient(sshConn, chans, reqs)
	sftpClient, err := sftp.NewClient(sshClient)
	if err != nil {
		_ = sshClient.Close()
		return nil, fmt.Errorf("sftp session: %w", err)
	}
	return &sqliteSFTP{client: sftpClient, ssh: sshClient}, nil
}

func (c *sqliteSFTP) download(remotePath, localPath string, allowEmpty bool) error {
	in, err := c.client.Open(remotePath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(localPath)
	if err != nil {
		return err
	}
	n, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(localPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(localPath)
		return closeErr
	}
	if n == 0 && !allowEmpty {
		_ = os.Remove(localPath)
		return fmt.Errorf("remote SQLite file is empty: %s", remotePath)
	}
	return nil
}

func sqliteReplaceRemoteFile(c *sftp.Client, tmp, target string) error {
	if err := c.PosixRename(tmp, target); err == nil {
		return nil
	}
	if err := c.Rename(tmp, target); err == nil {
		return nil
	}
	if err := c.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return c.Rename(tmp, target)
}

func sqliteDumpRemote(ctx context.Context, sc ServerConfig, dbName, outFile string, log Logger) error {
	sourcePath, err := validateRemoteSQLitePath(dbName)
	if err != nil {
		return err
	}
	c, err := openSQLiteSFTP(ctx, sc.SSH)
	if err != nil {
		return fmt.Errorf("SFTP connection failed: %w", err)
	}
	defer c.Close()

	localDB := filepath.Join(filepath.Dir(outFile), "sftp_download.db")
	defer func() {
		for _, suffix := range []string{"", "-wal", "-shm"} {
			_ = os.Remove(localDB + suffix)
		}
	}()

	info, err := c.client.Stat(sourcePath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("SQLite database file does not exist: %s", sourcePath)
		}
		return fmt.Errorf("SQLite database file: %w", err)
	}
	if info.IsDir() {
		return fmt.Errorf("SQLite path is a directory: %s", sourcePath)
	}
	if err := c.download(sourcePath, localDB, false); err != nil {
		return fmt.Errorf("download remote SQLite file: %w", err)
	}
	var companions []string
	for _, suffix := range []string{"-wal", "-shm"} {
		remote := sourcePath + suffix
		info, err := c.client.Stat(remote)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("check remote SQLite file %s: %w", remote, err)
		}
		if info.IsDir() {
			continue
		}
		if err := c.download(remote, localDB+suffix, true); err != nil {
			return fmt.Errorf("download remote SQLite file: %w", err)
		}
		companions = append(companions, suffix)
	}
	if len(companions) > 0 {
		logf(log, "warning", "Downloaded SQLite database via SFTP (best-effort: WAL files %s were downloaded sequentially and may not be consistent)", strings.Join(companions, ", "))
	} else {
		logf(log, "info", "Downloaded SQLite database via SFTP from %s@%s", sc.SSH.Username, sc.SSH.Host)
	}
	if err := sqliteDumpLocal(ctx, localDB, outFile); err != nil {
		return err
	}
	logf(log, "info", "Backed up SQLite database: %s", sourcePath)
	return nil
}

func sqliteRestoreRemote(ctx context.Context, sc ServerConfig, targetDB, inputFile string, log Logger) error {
	targetPath, err := validateRemoteSQLitePath(targetDB)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	c, err := openSQLiteSFTP(ctx, sc.SSH)
	if err != nil {
		return fmt.Errorf("SFTP connection failed: %w", err)
	}
	defer c.Close()

	in, err := os.Open(inputFile)
	if err != nil {
		return fmt.Errorf("open dump file: %w", err)
	}
	defer in.Close()

	dir := pathpkg.Dir(targetPath)
	if dir != "" && dir != "." && dir != "/" {
		if err := c.client.MkdirAll(dir); err != nil {
			return fmt.Errorf("create remote SQLite directory: %w", err)
		}
	}
	tmp := targetPath + ".part"
	done := false
	defer func() {
		if !done {
			_ = c.client.Remove(tmp)
		}
	}()
	out, err := c.client.Create(tmp)
	if err != nil {
		return fmt.Errorf("create remote SQLite file: %w", err)
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return fmt.Errorf("write remote SQLite file: %w", err)
	}
	if err := out.Close(); err != nil {
		return fmt.Errorf("close remote SQLite file: %w", err)
	}
	// A stale write-ahead log from the previous database would corrupt the
	// restored file, so remove companions before swapping it in.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = c.client.Remove(targetPath + suffix)
	}
	if err := sqliteReplaceRemoteFile(c.client, tmp, targetPath); err != nil {
		return fmt.Errorf("replace remote SQLite database: %w", err)
	}
	done = true
	logf(log, "info", "Restored SQLite database via SFTP: %s@%s", sc.SSH.Username, sc.SSH.Host)
	return nil
}

func sqliteTestRemote(ctx context.Context, sc ServerConfig, paths []string) TestResult {
	c, err := openSQLiteSFTP(ctx, sc.SSH)
	if err != nil {
		return testFailed("SFTP connection failed: " + err.Error())
	}
	defer c.Close()
	var failures []string
	var totalSize int64
	for _, rawPath := range paths {
		remotePath, err := validateRemoteSQLitePath(rawPath)
		if err != nil {
			failures = append(failures, err.Error())
			continue
		}
		info, err := c.client.Stat(remotePath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				failures = append(failures, "Remote file does not exist: "+remotePath)
			} else {
				failures = append(failures, fmt.Sprintf("Remote file error (%s): %v", remotePath, err))
			}
			continue
		}
		if info.IsDir() {
			failures = append(failures, "Path is not a file: "+remotePath)
			continue
		}
		totalSize += info.Size()
	}
	if len(failures) > 0 {
		return testFailed(strings.Join(failures, "\n"))
	}
	details := map[string]string{
		"dbms":     "SQLite (remote)",
		"path":     strings.Join(paths, ", "),
		"output":   fmt.Sprintf("SQLite remote via SFTP (%d bytes)", totalSize),
		"ssh_host": sc.SSH.Host,
	}
	return testSucceeded(details)
}
