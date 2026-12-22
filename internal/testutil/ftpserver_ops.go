package testutil

import (
	"io"
	"os"
	"path/filepath"
	"strconv"
)

func (s *ftpSession) handleAuthed(cmd, arg string) {
	target, err := s.localPath(arg)
	switch cmd {
	case "MKD":
		if err != nil {
			s.reply(550, "Invalid path")
			return
		}
		if err := os.MkdirAll(target, 0o750); err != nil {
			s.reply(550, "Cannot create directory")
			return
		}
		s.reply(257, "Directory created")
	case "CWD":
		if err != nil || s.statDir(target) != nil {
			s.reply(550, "No such directory")
			return
		}
		s.reply(250, "OK")
	case "PWD":
		s.reply(257, "\"/\"")
	case "SIZE":
		if err != nil {
			s.reply(550, "Invalid path")
			return
		}
		info, err := os.Stat(target)
		if err != nil || info.IsDir() {
			s.reply(550, "File unavailable")
			return
		}
		s.reply(213, strconv.FormatInt(info.Size(), 10))
	case "DELE":
		if err != nil {
			s.reply(550, "Invalid path")
			return
		}
		if err := os.Remove(target); err != nil {
			s.reply(550, "Delete failed")
			return
		}
		s.reply(250, "Deleted")
	case "RNFR":
		if err != nil {
			s.reply(550, "Invalid path")
			return
		}
		if _, err := os.Stat(target); err != nil {
			s.reply(550, "File unavailable")
			return
		}
		s.pendingFrom = target
		s.reply(350, "Ready for RNTO")
	case "RNTO":
		if err != nil || s.pendingFrom == "" {
			s.reply(550, "Rename failed")
			return
		}
		if err := os.Rename(s.pendingFrom, target); err != nil {
			s.reply(550, "Rename failed")
			return
		}
		s.pendingFrom = ""
		s.reply(250, "Renamed")
	case "STOR":
		s.receiveFile(target, err)
	case "RETR":
		s.sendFile(target, err)
	default:
		s.reply(502, "Command not implemented")
	}
}

func (s *ftpSession) statDir(p string) error {
	info, err := os.Stat(p)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return os.ErrNotExist
	}
	return nil
}

func (s *ftpSession) receiveFile(target string, pathErr error) {
	if pathErr != nil {
		s.reply(550, "Invalid path")
		return
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o750); err != nil {
		s.reply(550, "Cannot create directory")
		return
	}
	data, err := s.dataConn()
	if err != nil {
		s.reply(425, "No data connection")
		return
	}
	s.reply(150, "Opening data connection")
	body, readErr := io.ReadAll(data)
	_ = data.Close()
	if readErr != nil {
		s.reply(426, "Transfer aborted")
		return
	}
	if err := os.WriteFile(target, body, 0o600); err != nil {
		s.reply(550, "Write failed")
		return
	}
	s.reply(226, "Transfer complete")
}

func (s *ftpSession) sendFile(target string, pathErr error) {
	if pathErr != nil {
		s.reply(550, "Invalid path")
		return
	}
	info, err := os.Stat(target)
	if err != nil || info.IsDir() {
		s.reply(550, "File unavailable")
		return
	}
	body, err := os.ReadFile(target)
	if err != nil {
		s.reply(550, "Read failed")
		return
	}
	data, err := s.dataConn()
	if err != nil {
		s.reply(425, "No data connection")
		return
	}
	s.reply(150, "Opening data connection")
	_, _ = data.Write(body)
	_ = data.Close()
	s.reply(226, "Transfer complete")
}
