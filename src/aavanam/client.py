"""Clients of the write socket and of the read socket of `aavanam-server`, with the standard library only.

`WriteClient(path).call(operation, request)` has the form of `Store.call`. Thus `ChainedLogStore` takes the client in
place of a store. The write socket has the paths and the responses of the network read binding (NET-TRN-1 to
NET-TRN-4). It is not a part of that binding (NET-TRN-5).

`ReadClient(path).call(operation, request)` has the same form for the read socket, which serves the network read
binding. It refuses each operation that the binding does not have (NET-SCP-3), with no connect (`OperationRefused`).

A call returns only a result envelope that the server sent. Each other outcome raises `TransportError`:

- the socket is absent, or the path of the socket does not pass the checks of the server (`SocketRefused`);
- the connection closes before the end of the response;
- the HTTP status is not 200, or the body is not a JSON text with the envelope of the operation (STS-ENV-1);
- the response is larger than `max_response_bytes`;
- the call does not end in `timeout` seconds.

`TransportError.sent` tells if the operation can have run. If it is false, the client sent no byte of the request,
and the operation did not run. If it is true, the error does not tell if the operation ran: the store can have the
write, also after a time limit. The client never sends a request again. The caller reads the store, then decides.
A read changes no content, so the caller of a `ReadClient` can send the call again.
"""
from __future__ import annotations

import http.client
import io
import json
import math
import os
import socket
import stat
import time
from types import SimpleNamespace
from urllib.parse import quote

from .jsontext import loads, number_value

# The server stops a response 90 seconds after the request, with its default deadline of 30 seconds.
TIMEOUT = 120.0
# The server permits a request of 256 MiB by default. Thus `producer_get` can give each object that a put can write.
MAX_RESPONSE_BYTES = 512 << 20
PIECE = 1 << 20  # the bytes of one read of the body
MAX_LINKS = 40  # the symbolic links in the path of a socket folder, as in the server


# The operations that are not in the network read binding (NET-SCP-1, NET-SCP-3). The list names what the client
# refuses, so an operation of a later `api_minor` goes to the server. The read listener runs no operation that is not
# in the binding, also if this list does not have it.
NOT_IN_READ_BINDING = frozenset((
    'put', 'import', 'create_snapshot', 'create_candidate', 'publish', 'execution_inputs', 'build_inputs', 'remove',
    'removals', 'gc_collect', 'activate_set', 'active_set', 'declare_statement_root', 'rotate_statement_keys',
    'producer_put', 'producer_get', 'producer_forget', 'producer_removals', 'producer_append', 'producer_read',
    'producer_keys', 'producer_logs'))


class TransportError(Exception):
    """The call gave no result envelope. If `sent` is true, the operation can have run: `ran` tells the effect."""

    def __init__(self, message: str, sent: bool, ran: str = 'The store can have the write'):
        super().__init__(f'{message}. {ran if sent else "The operation did not run"}')
        self.sent = sent


class SocketRefused(TransportError):
    """The path of the socket does not pass the checks. The client did not connect."""

    def __init__(self, message: str):
        super().__init__(message, sent=False)


class OperationRefused(TransportError):
    """The operation is not in the network read binding (NET-SCP-3). The client did not connect."""

    def __init__(self, message: str):
        super().__init__(message, sent=False)


def _entry(path: str, uid: int) -> os.stat_result:
    """Check one folder or link on the path of the socket folder."""
    info = os.lstat(path)
    if info.st_uid not in (uid, 0):
        raise SocketRefused(f'the root or the user of this process must own {path!r}')
    if stat.S_ISLNK(info.st_mode):
        return info
    if not stat.S_ISDIR(info.st_mode):
        raise SocketRefused(f'{path!r} is not a folder')
    if info.st_mode & 0o022 and not info.st_mode & stat.S_ISVTX:
        raise SocketRefused(f'the folder {path!r} has write permission for a group or other users and no sticky bit')
    return info


def check_socket(path: str) -> None:
    """Refuse a socket that a different local user can replace.

    The checks are those of the server (`checkSocketFolder` in backend/cmd/aavanam-server/listen_unix.go). They follow
    the path from the root, one name at a time, as the operating system does, so the path must not be clean. The root
    or the user must own each folder and each link. A folder above the socket folder that a group or other users can
    write to must have the sticky bit. The user must own the socket folder, and only the user can write to it. The
    socket must be a socket file of the user with mode 0600, not a link.
    """
    if not hasattr(os, 'geteuid') or not hasattr(socket, 'AF_UNIX'):
        raise SocketRefused('the socket needs a Unix system')
    if not path.startswith('/') or '\0' in path:
        raise SocketRefused('the path of the socket must be an absolute file path')
    uid = os.geteuid()
    _entry('/', uid)
    current, links = '/', 0
    names = path[:path.rindex('/')].split('/')[::-1]  # the next name is the last
    while names:
        name = names.pop()
        if name in ('', '.'):
            continue
        if name == '..':  # `current` has no link in its path, so its parent is a lexical parent
            current = os.path.dirname(current)
            continue
        following = os.path.join(current, name)
        if stat.S_ISLNK(_entry(following, uid).st_mode):
            links += 1
            if links > MAX_LINKS:
                raise SocketRefused(f'the path has more than {MAX_LINKS} symbolic links')
            target = os.readlink(following)
            if target.startswith('/'):
                current = '/'
            names += target.split('/')[::-1]
            continue
        current = following
    info = os.lstat(current)
    if info.st_uid != uid:
        raise SocketRefused(f'the user of this process must own the folder {current!r}')
    if info.st_mode & 0o022:
        raise SocketRefused(f'the folder {current!r} must have no write permission for a group or other users')
    info = os.lstat(path)
    if not stat.S_ISSOCK(info.st_mode):
        raise SocketRefused(f'{path!r} is not a socket')
    if info.st_uid != uid:
        raise SocketRefused(f'the user of this process must own the socket {path!r}')
    if stat.S_IMODE(info.st_mode) != 0o600:
        raise SocketRefused(f'the socket {path!r} must have mode 0600')


class _Received(io.RawIOBase):
    """The bytes of a connection. Each read gets only the time that remains to the deadline of the call."""

    def __init__(self, connection: socket.socket, remaining):
        self.connection, self.remaining = connection, remaining

    def readable(self) -> bool:
        return True

    def readinto(self, buffer) -> int:
        self.connection.settimeout(self.remaining())
        return self.connection.recv_into(buffer)


def _constant(text: str):
    raise ValueError(f'{text} is not JSON')


class _SocketClient:
    """The operations of a store behind the socket at `path`.

    `timeout` is the limit in seconds of one full call: the connect, the send and the read of the response.
    `max_response_bytes` is the limit of the body of a response. Each call checks the path, then uses a new
    connection. Thus threads can share a client, and a client needs no close.
    """

    _ran = 'The store can have the write'  # the effect that an operation can have after an error with `sent` true

    def __init__(self, path, *, timeout: float = TIMEOUT, max_response_bytes: int = MAX_RESPONSE_BYTES):
        if not (timeout > 0 and math.isfinite(timeout)):
            raise ValueError('the timeout must be a finite number of seconds that is more than zero')
        if max_response_bytes <= 0:
            raise ValueError('max_response_bytes must be more than zero')
        self.path, self.timeout, self.max_response_bytes = os.fsdecode(path), timeout, max_response_bytes

    def call(self, operation: str, request) -> dict:
        """Send one operation one time, and return the envelope of the server. A status other than `ok` is a result,
        not an error (NET-TRN-3). An operation name that is not text, or a request with no JSON form, raises
        `ValueError` before the connect."""
        try:
            name = quote(operation.encode('utf-8'), safe='')
            body = json.dumps(request, allow_nan=False).encode('ascii')
        except (AttributeError, TypeError, ValueError, RecursionError) as exc:
            raise ValueError(f'the call has no JSON form: {exc}') from exc
        head = (f'POST /v1/op/{name} HTTP/1.1\r\nHost: localhost\r\nContent-Type: application/json\r\n'
                f'Content-Length: {len(body)}\r\nConnection: close\r\n\r\n').encode('ascii')
        end, sent = time.monotonic() + self.timeout, False

        def remaining() -> float:
            left = end - time.monotonic()
            if left <= 0:
                raise TimeoutError(f'the call did not end in {self.timeout} seconds')
            return left

        try:
            check_socket(self.path)
            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as connection:
                connection.settimeout(remaining())
                connection.connect(self.path)
                connection.settimeout(remaining())
                sent = True
                connection.sendall(head + body)  # the timeout of sendall is for all the bytes
                return self._envelope(operation, self._body(_Received(connection, remaining)))
        except (OSError, http.client.HTTPException, ValueError) as exc:
            raise TransportError(f'{operation} on {self.path!r} gave no result: {exc or type(exc).__name__}',
                                 sent, self._ran) from exc

    def _body(self, received: _Received) -> bytes:
        """Read one HTTP response. Return the body of a response with the HTTP status 200."""
        with http.client.HTTPResponse(SimpleNamespace(makefile=lambda mode: io.BufferedReader(received)),
                                      method='POST') as response:
            response.begin()
            if response.status != 200:  # the response has no envelope (NET-TRN-4)
                raise ValueError(f'the HTTP status is {response.status}')
            length, data = response.length, bytearray()  # a chunked response has no length
            size = length or 0
            while size <= self.max_response_bytes and (piece := response.read(PIECE)):
                data += piece
                size = max(size, len(data))
            if size > self.max_response_bytes:
                raise ValueError(f'the response is larger than {self.max_response_bytes} bytes')
            if length is not None and len(data) != length:  # `read` with a size does not check the length
                raise ValueError('the connection closed before the end of the response')
            return bytes(data)

    @staticmethod
    def _envelope(operation: str, body: bytes) -> dict:
        """The envelope in a body. The numbers have the values of the reference store (IDN-CAN-1)."""
        try:
            result = loads(body.decode('utf-8'), parse_float=number_value, parse_constant=_constant)
        except ValueError as exc:
            raise ValueError(f'the body of the response is not JSON: {exc}') from exc
        if not (isinstance(result, dict) and result.get('operation') == operation
                and isinstance(result.get('status'), str) and isinstance(result.get('reasons'), list)
                and 'operation_profile' in result and 'context' in result):
            raise ValueError('the body of the response is not the envelope of the operation')
        return result


class WriteClient(_SocketClient):
    """The operations of a store behind the write socket at `path` (`aavanam-server --write-socket`)."""


class ReadClient(_SocketClient):
    """The operations of the network read binding behind the read socket at `path` (`aavanam-server --read-socket`).

    The checks of the path are those of `WriteClient`. Thus the server runs as the user of this process, and the socket
    has the default mode 0600.
    """

    _ran = 'The operation can have run. It changes no content'

    def call(self, operation: str, request) -> dict:
        """As `WriteClient.call`. An operation that is not in the binding raises `OperationRefused` before the
        connect. The server gives an envelope for a name that it does not know (NET-SCP-2)."""
        if isinstance(operation, str) and operation in NOT_IN_READ_BINDING:
            raise OperationRefused(f'{operation!r} is not an operation of the network read binding')
        return super().call(operation, request)
