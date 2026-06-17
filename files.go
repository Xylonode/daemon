package main

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Max size we'll read/write through the JSON control channel (1 MiB). Larger
// transfers are a job for SFTP (future).
const maxFileBytes = 1 << 20

// resolvePath maps a server-relative path to an absolute path inside that
// server's volume, rejecting anything that escapes the root.
func resolvePath(serverID, rel string) (string, error) {
	root := filepath.Join(volumeRoot, serverID)
	abs := filepath.Join(root, filepath.Clean("/"+rel))
	if abs != root && !strings.HasPrefix(abs, root+string(os.PathSeparator)) {
		return "", errors.New("path escapes server root")
	}
	return abs, nil
}

func errResult(err error) filesResult { return filesResult{OK: false, Error: err.Error()} }

func fileList(serverID, rel string) filesResult {
	abs, err := resolvePath(serverID, rel)
	if err != nil {
		return errResult(err)
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		return errResult(err)
	}
	out := make([]fileEntry, 0, len(ents))
	for _, e := range ents {
		t := "file"
		if e.IsDir() {
			t = "dir"
		}
		fe := fileEntry{Name: e.Name(), Type: t}
		if info, err := e.Info(); err == nil {
			fe.Size = info.Size()
			fe.Modified = info.ModTime().UTC().Format(time.RFC3339)
		}
		out = append(out, fe)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Type != out[j].Type {
			return out[i].Type == "dir" // directories first
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return filesResult{OK: true, Entries: out}
}

func fileRead(serverID, rel string) filesResult {
	abs, err := resolvePath(serverID, rel)
	if err != nil {
		return errResult(err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		return errResult(err)
	}
	if info.Size() > maxFileBytes {
		return errResult(errors.New("file too large to edit in the panel"))
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return errResult(err)
	}
	return filesResult{OK: true, Content: string(data)}
}

func fileWrite(serverID, rel, content string) filesResult {
	if len(content) > maxFileBytes {
		return errResult(errors.New("content too large"))
	}
	abs, err := resolvePath(serverID, rel)
	if err != nil {
		return errResult(err)
	}
	if err := os.WriteFile(abs, []byte(content), 0o644); err != nil {
		return errResult(err)
	}
	return filesResult{OK: true}
}

func fileDelete(serverID, rel string) filesResult {
	abs, err := resolvePath(serverID, rel)
	if err != nil {
		return errResult(err)
	}
	if err := os.RemoveAll(abs); err != nil {
		return errResult(err)
	}
	return filesResult{OK: true}
}

func fileRename(serverID, from, to string) filesResult {
	src, err := resolvePath(serverID, from)
	if err != nil {
		return errResult(err)
	}
	dst, err := resolvePath(serverID, to)
	if err != nil {
		return errResult(err)
	}
	if err := os.Rename(src, dst); err != nil {
		return errResult(err)
	}
	return filesResult{OK: true}
}

func fileMkdir(serverID, rel string) filesResult {
	abs, err := resolvePath(serverID, rel)
	if err != nil {
		return errResult(err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return errResult(err)
	}
	return filesResult{OK: true}
}
