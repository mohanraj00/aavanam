package main

import (
	"net"
	"os"
	"path/filepath"
	"testing"
)

// The peer user of a connection from this process is the effective user of this process.
func TestSocketPeerUser(t *testing.T) {
	listener, err := net.Listen("unix", filepath.Join(folder(t), "p.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := net.Dial("unix", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	uid, err := socketPeerUser(conn)
	if err != nil {
		t.Fatal(err)
	}
	if uid != os.Geteuid() {
		t.Errorf("the peer user is %d, not %d", uid, os.Geteuid())
	}
	tcp, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer tcp.Close()
	other, err := net.Dial("tcp", tcp.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	if _, err := socketPeerUser(other); err == nil {
		t.Error("a TCP connection gave a peer user")
	}

	// With an owner mode, the listener of the service has the peer check. With a group mode, it does not.
	dir := folder(t)
	owner, err := listenSocket(filepath.Join(dir, "o.sock"), 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, ok := owner.(*ownerListener); !ok {
		t.Errorf("the listener with mode 0600 has no peer check: %T", owner)
	}
	group, err := listenSocket(filepath.Join(dir, "g.sock"), 0o660)
	if err != nil {
		t.Fatal(err)
	}
	defer group.Close()
	if _, ok := group.(*ownerListener); ok {
		t.Error("the listener with mode 0660 has a peer check")
	}
}
