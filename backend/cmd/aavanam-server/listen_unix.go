//go:build unix

package main

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

func listenSocket(path string, mode os.FileMode) (net.Listener, error) {
	listener, err := socketListener(path, mode, bindSocket)
	if err != nil {
		return nil, err
	}
	// A mode with group or other permissions gives access to other users. The peer check is then not applicable.
	if socketPeerUser == nil || mode&0o077 != 0 {
		return listener, nil
	}
	return &ownerListener{Listener: listener, uid: os.Geteuid(), peerUser: socketPeerUser}, nil
}

// ownerListener accepts a connection only from a process of one user. On a system that does not apply
// the mode of a socket file at connect, or with an access list on the socket, the mode 0600 alone does
// not stop a different user (security finding G2).
type ownerListener struct {
	net.Listener
	uid      int
	peerUser func(net.Conn) (int, error)
}

// Accept closes each connection of a different user, and each connection with no readable peer user.
func (l *ownerListener) Accept() (net.Conn, error) {
	for {
		conn, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		if uid, err := l.peerUser(conn); err == nil && uid == l.uid {
			return conn, nil
		}
		_ = conn.Close()
	}
}

var socketMask sync.Mutex

func bindSocket(path string, mode os.FileMode) (net.Listener, error) {
	// The file mode mask applies to the process. Set the mask only during the bind.
	socketMask.Lock()
	defer socketMask.Unlock()
	old := syscall.Umask(int(0o777 &^ mode))
	defer syscall.Umask(old)
	return net.Listen("unix", path)
}

func socketListener(path string, mode os.FileMode, listen func(string, os.FileMode) (net.Listener, error)) (net.Listener, error) {
	// On Linux, an abstract socket has no file or mode. Use only a file path.
	if !filepath.IsAbs(path) || strings.ContainsRune(path, 0) {
		return nil, errors.New("the path of the socket must be an absolute file path")
	}
	// Do not clean the path. The operating system follows a link before a ".." name, and a clean removes both.
	if err := checkSocketFolder(path[:strings.LastIndexByte(path, '/')+1], os.Geteuid()); err != nil {
		return nil, fmt.Errorf("the folder of the socket %q: %w", path, err)
	}
	lockPath := path + ".lock"
	unlock, err := lockSocketFile(lockPath)
	if err != nil {
		return nil, fmt.Errorf("the socket lock %q: %w", lockPath, err)
	}
	// Keep the lock until the listener closes. A second start on the same path then gets no lock, so it
	// never reaches the connection check and cannot remove the socket of a service that runs.
	held := false
	defer func() {
		if !held && unlock != nil {
			unlock()
		}
	}()
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("the path has a file that is not a socket")
		}
		if unlock == nil {
			return nil, fmt.Errorf("the socket %q already exists. Make sure that no service uses the socket. Then remove the file", path)
		}
		conn, err := net.DialTimeout("unix", path, time.Second)
		if err == nil {
			_ = conn.Close()
			return nil, errors.New("a service that runs has the socket")
		}
		// A permission error or a timeout gives no evidence that the socket is stale.
		if !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, fmt.Errorf("cannot check if the socket is stale: %w", err)
		}
		current, err := os.Lstat(path)
		if err != nil {
			return nil, err
		}
		if !os.SameFile(info, current) {
			return nil, errors.New("the socket changed during the check")
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := listen(path, mode)
	if err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		_ = listener.Close()
		return nil, err
	}
	if info.Mode() != os.ModeSocket|mode {
		_ = listener.Close()
		return nil, fmt.Errorf("the socket file must have mode %04o", mode)
	}
	if unlock == nil {
		return listener, nil
	}
	held = true
	return &lockedListener{Listener: listener, unlock: unlock}, nil
}

// lockedListener is a socket listener that holds the socket lock of its path.
type lockedListener struct {
	net.Listener
	unlock func()
	once   sync.Once
}

// Close removes the socket file first, then releases the lock.
func (l *lockedListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(l.unlock)
	return err
}

// maxSocketLinks is the maximum number of symbolic links in the path of a socket folder.
const maxSocketLinks = 40

// checkSocketFolder refuses a socket folder that a different local user can change. A different user
// can otherwise make the lock file first, or replace the socket after the bind.
//
// The check follows the folder path from the root, one name at a time, as the operating system does. It
// follows each symbolic link, and a ".." name gives the parent of the folder that the names before it
// gave. Thus the path must not be clean: a clean removes a link name that a ".." name follows. The root or the service user must own each folder and each link on the path. A folder above the
// socket folder that a group or other users can write to must have the sticky bit. The service user must
// own the socket folder, and a group or other users must not have write permission on it.
func checkSocketFolder(dir string, uid int) error {
	if err := checkSocketPathEntry("/", uid); err != nil {
		return err
	}
	current := "/"
	names := strings.Split(dir, "/")
	links := 0
	for len(names) > 0 {
		name := names[0]
		names = names[1:]
		switch name {
		case "", ".":
			continue
		case "..":
			// The current folder has no link in its path, so its parent is a lexical parent.
			current = filepath.Dir(current)
			continue
		}
		next := filepath.Join(current, name)
		info, err := os.Lstat(next)
		if err != nil {
			return err
		}
		if err := checkSocketPathEntry(next, uid); err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			links++
			if links > maxSocketLinks {
				return fmt.Errorf("the path has more than %d symbolic links", maxSocketLinks)
			}
			target, err := os.Readlink(next)
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) {
				current = "/"
			}
			names = append(strings.Split(target, "/"), names...)
			continue
		}
		current = next
	}
	info, err := os.Lstat(current)
	if err != nil {
		return err
	}
	if stat, ok := info.Sys().(*syscall.Stat_t); !ok || int(stat.Uid) != uid {
		return fmt.Errorf("the service user must own the folder %q", current)
	}
	if info.Mode().Perm()&0o022 != 0 {
		return fmt.Errorf("the folder %q must have no write permission for a group or other users", current)
	}
	return nil
}

// checkSocketPathEntry checks one folder or link on the path of a socket folder.
func checkSocketPathEntry(path string, uid int) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return fmt.Errorf("cannot read the owner of %q", path)
	}
	if int(stat.Uid) != uid && stat.Uid != 0 {
		return fmt.Errorf("the root or the service user must own %q", path)
	}
	mode := info.Mode()
	if mode&os.ModeSymlink != 0 {
		return nil
	}
	if !mode.IsDir() {
		return fmt.Errorf("%q is not a folder", path)
	}
	if mode.Perm()&0o022 != 0 && mode&os.ModeSticky == 0 {
		return fmt.Errorf("the folder %q has write permission for a group or other users and no sticky bit", path)
	}
	return nil
}
