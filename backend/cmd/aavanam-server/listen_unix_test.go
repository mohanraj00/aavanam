//go:build unix

package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mohanraj00/aavanam/backend/core/jsontext"
	"github.com/mohanraj00/aavanam/backend/core/memstore"
	"github.com/mohanraj00/aavanam/backend/core/storagetest"
)

// The read API gives the same envelopes on the socket as on TCP (NET-TRN-3, NET-SCP-1, NET-SCP-3).
// The result of open_context has one item for the root (CTX-OPN-1).
func TestReadSocket(t *testing.T) {
	dir := folder(t)
	socket, writer := filepath.Join(dir, "r.sock"), filepath.Join(dir, "w.sock")
	o, err := parse([]string{"--read-socket", socket, "--read-socket-mode", "0660", "--write-socket", writer}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	storage := memstore.New()
	s, err := start(context.Background(), o, storage)
	if err != nil {
		t.Fatal(err)
	}
	defer s.stop()
	if len(s.listeners) != 2 || s.listeners[0].Addr().Network() != "unix" || s.listeners[1].Addr().Network() != "unix" {
		t.Fatalf("the service must have two Unix listeners: %v", s.listeners)
	}
	for path, mode := range map[string]os.FileMode{socket: 0o660, writer: 0o600} {
		info, err := os.Lstat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode() != os.ModeSocket|mode {
			t.Fatalf("the mode of %s is %v", path, info.Mode())
		}
	}
	tcp, err := start(context.Background(), options1(t), storage)
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.stop()
	read, write := over(socket), over(writer)
	defer read.CloseIdleConnections()
	defer write.CloseIdleConnections()
	const base = "http://socket/v1/op/"
	const profile = `"descriptor_profile":"aavanam/base/v1"`
	set := `{` + profile + `,"kind":"binding-set"}`
	_, body := post(t, write, base+"put", storagetest.Put([]string{set}))
	unit := `{` + profile + `,"kind":"knowledge-unit","binding_set":"` + field(t, body, "ref") + `"}`
	_, body = post(t, write, base+"put", storagetest.Put([]string{unit}))
	root := field(t, body, "ref")
	status, body := post(t, read, base+"open_context", `{"roots":["`+root+`"]}`)
	opened, parseErr := jsontext.Parse([]byte(body), jsontext.Strict)
	contextID, _ := opened.Get("context")
	result, _ := opened.Get("status")
	items, _ := opened.Get("items")
	if status != http.StatusOK || parseErr != nil || result.Str != "ok" || !strings.HasPrefix(contextID.Str, "ctx-") || len(items.Arr) != 1 {
		t.Fatalf("open_context on the socket: HTTP %d %s", status, body)
	}
	ref, _ := items.Arr[0].Get("ref")
	if ref.Kind != jsontext.String || ref.Str != root {
		t.Fatalf("open_context returned ref %q, want %q: %s", ref.Str, root, body)
	}
	for _, call := range []struct {
		operation, request, outcome string
		status                      int
	}{
		{"get", `{"context":"` + contextID.Str + `","refs":["` + root + `"]}`, `"status":"ok"`, http.StatusOK},
		{"open_context", `{"heads":[],"heads":[]}`, `"code":"duplicate_key"`, http.StatusOK},
		{"put", storagetest.Put([]string{set}), "Not Found", http.StatusNotFound},
	} {
		status, body := post(t, read, base+call.operation, call.request)
		tcpStatus, tcpBody := post(t, http.DefaultClient, tcp.ReadURL+"/v1/op/"+call.operation, call.request)
		if status != call.status || !strings.Contains(body, call.outcome) || status != tcpStatus || body != tcpBody {
			t.Errorf("%s: Unix HTTP %d %s, TCP HTTP %d %s", call.operation, status, body, tcpStatus, tcpBody)
		}
	}
}

func TestSocketModeAtBind(t *testing.T) {
	for _, mode := range []os.FileMode{0o000, 0o600, 0o660, 0o777} {
		t.Run(fmt.Sprintf("%04o", mode), func(t *testing.T) {
			path := filepath.Join(folder(t), "read.sock")
			listener, err := bindSocket(path, mode)
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			info, err := os.Lstat(path)
			if err != nil || info.Mode() != os.ModeSocket|mode {
				t.Fatalf("the bind must create a socket with mode %04o: %v %v", mode, info, err)
			}
		})
	}
}

func TestSocketFileCheck(t *testing.T) {
	dir := folder(t)
	openTCP := func(string, os.FileMode) (net.Listener, error) {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return listener, nil
	}
	if listener, err := socketListener(filepath.Join(dir, "none.sock"), 0o600, openTCP); err == nil {
		listener.Close()
		t.Error("a listener with no socket file at the path")
	}
	path := filepath.Join(dir, "read.sock")
	openUnix := func(path string, _ os.FileMode) (net.Listener, error) {
		listener, err := bindSocket(path, 0o660)
		if err != nil {
			t.Fatal(err)
		}
		return listener, nil
	}
	if listener, err := socketListener(path, 0o600, openUnix); err == nil {
		listener.Close()
		t.Fatal("the listener accepted a socket with mode 0660 when the configured mode is 0600")
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("the socket file must be absent after the listener closes: %v", err)
	}
}

// The service refuses a socket folder that a different local user can change (security finding G1).
func TestSocketFolderCheck(t *testing.T) {
	base := folder(t)
	uid := os.Geteuid()
	dir := func(path string, mode os.FileMode) string {
		t.Helper()
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		// Chmod gives the mode with no change from the file mode mask.
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		return path
	}
	link := func(target, path string) string {
		t.Helper()
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		return path
	}
	private := dir(filepath.Join(base, "private"), 0o700)
	readable := dir(filepath.Join(base, "readable"), 0o755)
	group := dir(filepath.Join(base, "group"), 0o770)
	other := dir(filepath.Join(base, "other"), 0o703)
	sticky := dir(filepath.Join(base, "sticky"), 0o777|os.ModeSticky)
	open := dir(filepath.Join(base, "open"), 0o777)
	underSticky := dir(filepath.Join(sticky, "sub"), 0o700)
	underOpen := dir(filepath.Join(open, "sub"), 0o700)
	for _, c := range []struct {
		name string
		dir  string
		uid  int
		ok   bool
	}{
		{"a private folder", private, uid, true},
		{"a folder that other users can read", readable, uid, true},
		{"a link to a private folder", link("private", filepath.Join(base, "relative")), uid, true},
		{"an absolute link to a private folder", link(private, filepath.Join(base, "absolute")), uid, true},
		{"a link with a parent name", link("../"+filepath.Base(base)+"/private", filepath.Join(base, "parent")), uid, true},
		{"a private folder in a folder with the sticky bit", underSticky, uid, true},
		{"a folder that a group can write to", group, uid, false},
		{"a folder that other users can write to", other, uid, false},
		{"a folder that all users can write to, with the sticky bit", sticky, uid, false},
		{"a private folder in a folder that all users can write to", underOpen, uid, false},
		{"a link to a folder that a group can write to", link("group", filepath.Join(base, "togroup")), uid, false},
		{"a folder of a different user", private, uid + 1, false},
		{"a folder that does not exist", filepath.Join(base, "none"), uid, false},
		{"a file", filepath.Join(base, "file"), uid, false},
		{"a link loop", link("loop", filepath.Join(base, "loop")), uid, false},
		// A clean of these paths gives the private folder. The operating system follows the link first.
		{"a link in a private folder, then a parent name", private + "/" + filepath.Base(link(readable, filepath.Join(private, "in"))) + "/../private", uid, true},
		{"a link to a folder below an open folder, then a parent name", private + "/" + filepath.Base(link(underOpen, filepath.Join(private, "out"))) + "/..", uid, false},
		{"a link to a folder below a sticky folder, then a parent name", private + "/" + filepath.Base(link(underSticky, filepath.Join(private, "up"))) + "/..", uid, false},
	} {
		if c.name == "a file" {
			if err := os.WriteFile(c.dir, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		err := checkSocketFolder(c.dir, c.uid)
		if c.ok && err != nil {
			t.Errorf("%s: %v", c.name, err)
		}
		if !c.ok && err == nil {
			t.Errorf("%s: the check accepted the folder", c.name)
		}
	}
	if uid == 0 {
		return
	}
	// The check occurs before the lock file. A refused folder thus gets no lock file and no socket.
	path := filepath.Join(group, "w.sock")
	if _, err := start(context.Background(), options1(t, "--write-socket", path), memstore.New()); err == nil {
		t.Fatal("the service started with a socket in a folder that a group can write to")
	}
	for _, name := range []string{path, path + ".lock"} {
		if _, err := os.Lstat(name); !os.IsNotExist(err) {
			t.Errorf("%s must not exist after the refusal: %v", name, err)
		}
	}
	// The service checks the folder that the operating system gets from the path, not the clean path.
	// The link "up" goes to a folder below the sticky folder, so "up/.." is the sticky folder.
	if _, err := start(context.Background(), options1(t, "--write-socket", private+"/up/../w.sock"), memstore.New()); err == nil {
		t.Fatal("the service started with a socket in a folder that all users can write to")
	}
	for _, name := range []string{"w.sock", "w.sock.lock"} {
		for _, parent := range []string{sticky, private} {
			if _, err := os.Lstat(filepath.Join(parent, name)); !os.IsNotExist(err) {
				t.Errorf("%s must not exist in %s after the refusal: %v", name, parent, err)
			}
		}
	}
	// The link "in" goes to a folder below the base, so "in/../private" is the private folder.
	s, err := start(context.Background(), options1(t, "--write-socket", private+"/in/../private/w.sock"), memstore.New())
	if err != nil {
		t.Fatal(err)
	}
	s.stop()
}

// The listener closes a connection of a different user and a connection with no readable peer user. It
// then accepts the next connection of its user (security finding G2).
func TestOwnerListener(t *testing.T) {
	inner, err := net.Listen("unix", filepath.Join(folder(t), "o.sock"))
	if err != nil {
		t.Fatal(err)
	}
	users := []struct {
		uid int
		err error
	}{{8, nil}, {7, errors.New("no peer user")}, {7, nil}}
	calls := 0
	listener := &ownerListener{Listener: inner, uid: 7, peerUser: func(net.Conn) (int, error) {
		user := users[calls]
		calls++
		return user.uid, user.err
	}}
	defer listener.Close()
	clients := make([]net.Conn, len(users))
	for i := range users {
		// The inner listener keeps each connection in its queue, in the sequence of the connects.
		if clients[i], err = net.Dial("unix", inner.Addr().String()); err != nil {
			t.Fatal(err)
		}
		defer clients[i].Close()
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if calls != len(users) {
		t.Fatalf("the listener read the peer user %d times, not %d", calls, len(users))
	}
	if _, err := conn.Write([]byte("a")); err != nil {
		t.Fatal(err)
	}
	for i, client := range clients {
		if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		n, err := client.Read(make([]byte, 1))
		if last := i == len(clients)-1; last && (n != 1 || err != nil) {
			t.Errorf("the connection of the service user got no data: %v", err)
		} else if !last && err != io.EOF {
			t.Errorf("connection %d must be closed: %d bytes, %v", i, n, err)
		}
	}
	inner.Close()
	if _, err := listener.Accept(); err == nil {
		t.Error("an accept on a closed listener gave no error")
	}
}
