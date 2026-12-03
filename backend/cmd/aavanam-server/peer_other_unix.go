//go:build unix && !linux

package main

import "net"

// The standard library reads the peer user of a Unix socket connection only on Linux. On the other Unix
// systems the service has no peer check, and the mode of the socket file controls access.
var socketPeerUser func(net.Conn) (int, error)
