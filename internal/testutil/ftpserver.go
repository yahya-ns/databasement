package testutil

import (
	"bufio"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"fmt"
	"math/big"
	"net"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// FTPServer is a minimal in-process FTP server for tests.
type FTPServer struct {
	Host     string
	Port     int
	Root     string
	Username string
	Password string
	TLS      bool

	listener net.Listener
	tlsCfg   *tls.Config
	mu       sync.Mutex
	conns    []net.Conn
}

// StartFTPServer starts a plain FTP server on 127.0.0.1:0 rooted at rootDir.
func StartFTPServer(t *testing.T, rootDir, username, password string) *FTPServer {
	t.Helper()
	return startFTPServer(t, rootDir, username, password, false)
}

// StartFTPServerTLS starts an FTP server that accepts AUTH TLS.
func StartFTPServerTLS(t *testing.T, rootDir, username, password string) *FTPServer {
	t.Helper()
	return startFTPServer(t, rootDir, username, password, true)
}

func startFTPServer(t *testing.T, rootDir, username, password string, withTLS bool) *FTPServer {
	t.Helper()
	s := &FTPServer{Root: rootDir, Username: username, Password: password, TLS: withTLS}
	if withTLS {
		s.tlsCfg = &tls.Config{Certificates: []tls.Certificate{selfSignedCert(t)}}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ftp listen: %v", err)
	}
	s.listener = ln
	host, portStr, err := net.SplitHostPort(ln.Addr().String())
	if err != nil {
		t.Fatalf("ftp split host port: %v", err)
	}
	s.Host = host
	s.Port, _ = strconv.Atoi(portStr)
	t.Cleanup(func() {
		_ = ln.Close()
		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
	})
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
			go s.serve(conn)
		}
	}()
	return s
}

func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("key pair: %v", err)
	}
	return cert
}

type ftpSession struct {
	srv          *FTPServer
	conn         net.Conn
	r            *bufio.Reader
	w            *bufio.Writer
	user         string
	authed       bool
	dataTLS      bool
	pasvListener net.Listener
	activeAddr   string
	pendingFrom  string
}

func (s *FTPServer) serve(conn net.Conn) {
	sess := &ftpSession{srv: s, conn: conn, r: bufio.NewReader(conn), w: bufio.NewWriter(conn)}
	defer func() {
		if sess.pasvListener != nil {
			_ = sess.pasvListener.Close()
		}
		_ = conn.Close()
	}()
	sess.reply(220, "FTP test server ready")
	for {
		line, err := sess.r.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if !sess.handle(line) {
			return
		}
	}
}

func (s *ftpSession) reply(code int, msg string) {
	fmt.Fprintf(s.w, "%d %s\r\n", code, msg)
	_ = s.w.Flush()
}

func (s *ftpSession) localPath(p string) (string, error) {
	clean := path.Clean("/" + strings.ReplaceAll(p, "\\", "/"))
	rel := strings.TrimPrefix(clean, "/")
	target := filepath.Join(s.srv.Root, filepath.FromSlash(rel))
	rootClean := filepath.Clean(s.srv.Root)
	if target != rootClean && !strings.HasPrefix(target, rootClean+string(filepath.Separator)) {
		return "", fmt.Errorf("outside root")
	}
	return target, nil
}

func (s *ftpSession) dataConn() (net.Conn, error) {
	var conn net.Conn
	var err error
	if s.pasvListener != nil {
		if tcp, ok := s.pasvListener.(*net.TCPListener); ok {
			_ = tcp.SetDeadline(time.Now().Add(5 * time.Second))
		}
		conn, err = s.pasvListener.Accept()
		_ = s.pasvListener.Close()
		s.pasvListener = nil
		if err != nil {
			return nil, err
		}
	} else if s.activeAddr != "" {
		conn, err = net.DialTimeout("tcp", s.activeAddr, 5*time.Second)
		s.activeAddr = ""
		if err != nil {
			return nil, err
		}
	} else {
		return nil, fmt.Errorf("no data connection")
	}
	if s.dataTLS {
		return tls.Server(conn, s.srv.tlsCfg), nil
	}
	return conn, nil
}

func (s *ftpSession) handle(line string) bool {
	cmd, arg, _ := strings.Cut(line, " ")
	cmd = strings.ToUpper(cmd)
	switch cmd {
	case "AUTH":
		if !s.srv.TLS || strings.ToUpper(strings.TrimSpace(arg)) != "TLS" {
			s.reply(502, "AUTH not supported")
			return true
		}
		s.reply(234, "Proceed with TLS")
		tlsConn := tls.Server(s.conn, s.srv.tlsCfg)
		if err := tlsConn.Handshake(); err != nil {
			return false
		}
		s.conn = tlsConn
		s.r = bufio.NewReader(tlsConn)
		s.w = bufio.NewWriter(tlsConn)
	case "USER":
		s.user = arg
		s.reply(331, "Password required")
	case "PASS":
		if s.user == s.srv.Username && arg == s.srv.Password {
			s.authed = true
			s.reply(230, "Logged in")
		} else {
			s.reply(530, "Login incorrect")
		}
	case "PBSZ":
		s.reply(200, "OK")
	case "PROT":
		s.dataTLS = strings.EqualFold(strings.TrimSpace(arg), "P")
		s.reply(200, "OK")
	case "TYPE", "NOOP":
		s.reply(200, "OK")
	case "QUIT":
		s.reply(221, "Bye")
		return false
	case "EPSV":
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			s.reply(425, "Cannot open data port")
			return true
		}
		s.pasvListener = ln
		port := ln.Addr().(*net.TCPAddr).Port
		s.reply(229, fmt.Sprintf("Entering Extended Passive Mode (|||%d|)", port))
	case "PASV":
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			s.reply(425, "Cannot open data port")
			return true
		}
		s.pasvListener = ln
		port := ln.Addr().(*net.TCPAddr).Port
		s.reply(227, fmt.Sprintf("Entering Passive Mode (127,0,0,1,%d,%d)", port/256, port%256))
	case "PORT":
		parts := strings.Split(arg, ",")
		if len(parts) != 6 {
			s.reply(501, "Bad PORT")
			return true
		}
		p1, _ := strconv.Atoi(parts[4])
		p2, _ := strconv.Atoi(parts[5])
		s.activeAddr = net.JoinHostPort(strings.Join(parts[:4], "."), strconv.Itoa(p1*256+p2))
		s.reply(200, "OK")
	default:
		if !s.authed {
			s.reply(530, "Not logged in")
			return true
		}
		s.handleAuthed(cmd, arg)
	}
	return true
}
