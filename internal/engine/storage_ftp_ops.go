package engine

import (
	"fmt"
	"io"
	"path"
	"strings"
)

func (c *ftpConn) mkdirAll(dir string) error {
	clean := path.Clean(dir)
	if clean == "/" || clean == "." {
		return nil
	}
	parts := strings.Split(strings.TrimPrefix(clean, "/"), "/")
	current := "/"
	for _, part := range parts {
		if part == "" {
			continue
		}
		current = path.Join(current, part)
		// MKD fails with 550 when the directory already exists; ignore that.
		if _, _, err := c.cmd("MKD %s", current); err != nil {
			return err
		}
	}
	return nil
}

func (c *ftpConn) stor(remotePath string, in io.Reader) error {
	if code, msg, err := c.cmd("TYPE I"); err != nil {
		return err
	} else if code != 200 {
		return fmt.Errorf("TYPE I failed: %d %s", code, msg)
	}
	data, err := c.prepareData()
	if err != nil {
		return err
	}
	code, msg, err := c.cmd("STOR %s", remotePath)
	if err != nil {
		data.close()
		return err
	}
	if code != 150 && code != 125 {
		data.close()
		return fmt.Errorf("STOR failed: %d %s", code, msg)
	}
	conn, err := data.acquire()
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(conn, in)
	closeErr := conn.Close()
	if copyErr != nil {
		return fmt.Errorf("write remote file: %w", copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close data connection: %w", closeErr)
	}
	return c.expectFinal("STOR")
}

func (c *ftpConn) expectFinal(command string) error {
	code, msg, err := c.readReply()
	if err != nil {
		return err
	}
	if code != 226 && code != 250 {
		return fmt.Errorf("%s failed: %d %s", command, code, msg)
	}
	return nil
}

func (c *ftpConn) openRetr(remotePath string) (io.ReadCloser, error) {
	if code, msg, err := c.cmd("TYPE I"); err != nil {
		return nil, err
	} else if code != 200 {
		return nil, fmt.Errorf("TYPE I failed: %d %s", code, msg)
	}
	data, err := c.prepareData()
	if err != nil {
		return nil, err
	}
	code, msg, err := c.cmd("RETR %s", remotePath)
	if err != nil {
		data.close()
		return nil, err
	}
	if code != 150 && code != 125 {
		data.close()
		return nil, fmt.Errorf("RETR failed: %d %s", code, msg)
	}
	conn, err := data.acquire()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func (c *ftpConn) dele(remotePath string) error {
	code, msg, err := c.cmd("DELE %s", remotePath)
	if err != nil {
		return err
	}
	if code == 250 || code == 200 || code == 550 {
		return nil
	}
	return fmt.Errorf("DELE failed: %d %s", code, msg)
}

func (c *ftpConn) rename(from, to string) error {
	code, msg, err := c.cmd("RNFR %s", from)
	if err != nil {
		return err
	}
	if code != 350 {
		return fmt.Errorf("RNFR failed: %d %s", code, msg)
	}
	code, msg, err = c.cmd("RNTO %s", to)
	if err != nil {
		return err
	}
	if code != 250 {
		return fmt.Errorf("RNTO failed: %d %s", code, msg)
	}
	return nil
}

// ftpReadCloser finalizes the RETR reply once the data stream reaches EOF and
// owns the control connection until closed.
type ftpReadCloser struct {
	data   io.ReadCloser
	conn   *ftpConn
	done   bool
	closed bool
}

func (r *ftpReadCloser) Read(p []byte) (int, error) {
	if r.closed {
		return 0, io.EOF
	}
	n, err := r.data.Read(p)
	if err == io.EOF {
		if finishErr := r.finish(); finishErr != nil {
			return n, finishErr
		}
		return n, io.EOF
	}
	return n, err
}

func (r *ftpReadCloser) finish() error {
	if r.done {
		return nil
	}
	r.done = true
	closeErr := r.data.Close()
	finalErr := r.conn.expectFinal("RETR")
	r.conn.close()
	r.closed = true
	if closeErr != nil {
		return closeErr
	}
	return finalErr
}

func (r *ftpReadCloser) Close() error {
	if r.closed {
		return nil
	}
	if r.done {
		r.closed = true
		return nil
	}
	r.closed = true
	err := r.data.Close()
	r.conn.close()
	return err
}
