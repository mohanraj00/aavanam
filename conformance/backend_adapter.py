"""The conformance adapter of the Go drivers. Run: python3 -B conformance/runner.py --adapter backend_adapter:BackendAdapter

The writer store is the driver `aavanam-conform` (backend/, PostgreSQL). The device store and its local output
store are the driver `aavanam-device` (reference/, SQLite). A driver reads one JSON object for each line on its
input and writes one JSON object for each line on its output (docs/design/backend.md, section 6).

The environment selects the stores:

- AAVANAM_WRITER: `backend` (the default) or `reference`, the Python store in src/.
- AAVANAM_DEVICE: `go` (the default) or `reference`.
- AAVANAM_READ_HTTP: `0` sends each call of the writer store over the line protocol. If not, a call that does
  not write content goes to the network read binding of the driver (NET-TRN-1), if the driver has one.
- AAVANAM_CONFORM_BIN and AAVANAM_DEVICE_BIN: the command of each driver. If one is not set, the adapter
  builds the driver with `go build` into a temporary directory.
- AAVANAM_IMAGE_READ_URLS: the read URLs of the packaged servers, by the declared profiles. A key has the profile
  names in ascending order, with one space between two names. The empty key is the base profile only.
  The servers and the writer driver use the same PostgreSQL test database.

The driver `aavanam-conform` reads AAVANAM_STORAGE and AAVANAM_PG_DSN.
"""
from __future__ import annotations

import atexit
import base64
import json
import os
import shlex
import shutil
import subprocess
import sys
import tempfile
import urllib.error
import urllib.parse
import urllib.request
from datetime import timedelta
from pathlib import Path

ROOT = Path(__file__).resolve().parent.parent

# The operations that write or remove content, the operations of the producer section, `removals` and the two
# operations of the active set of a device store (BUN-SET-1). The network read binding does not have them (NET-SCP-3). Each other operation name goes to the read binding,
# also a name with no row in the operation table (NET-SCP-2).
WRITES = frozenset({'put', 'create_snapshot', 'create_candidate', 'publish', 'import', 'execution_inputs', 'build_inputs',
                    'producer_put', 'producer_get', 'producer_forget', 'producer_removals', 'producer_append', 'producer_read',
                    'producer_keys', 'producer_logs',
                    'remove', 'removals', 'gc_collect', 'activate_set', 'active_set'})
# The operations that a declared profile adds and that the read binding does not have (NET-SCP-1). The read
# listener gives HTTP 404 for such an operation (NET-SCP-3), so the call goes over the line protocol. The read
# binding has `semantic_search` for a store that declares its profile.
PROFILE_OPERATIONS = {'aavanam/signed-bundle/v1': frozenset({'declare_statement_root', 'rotate_statement_keys'})}
# A store declares this profile in place of the base profile. One driver then has one user store with the name `user` and no
# other store (USR-PRF-1): the driver of the writer store if the run has it, and if not the driver of the device store.
USER_PROFILE = 'aavanam/user-store/v1'
DRIVERS = {'conform': ('backend', './cmd/aavanam-conform', 'AAVANAM_CONFORM_BIN'),
           'device': ('reference', './cmd/aavanam-device', 'AAVANAM_DEVICE_BIN')}
HTTP_TIMEOUT = 120  # seconds, for one call of the read binding


class DriverError(RuntimeError):
    """A driver stopped, gave an error line or gave a response that is not a result envelope."""


def choice(name: str, values: tuple[str, ...]) -> str:
    value = os.environ.get(name, values[0])
    if value not in values:
        raise DriverError(f'{name} must be one of {", ".join(values)}, not {value!r}')
    return value


def command(driver: str, folder: str) -> list[str]:
    """The command of a driver: the environment value, or a new build in `folder`."""
    module, package, variable = DRIVERS[driver]
    if os.environ.get(variable):
        return shlex.split(os.environ[variable])
    binary = str(Path(folder) / f'aavanam-{driver}')
    built = subprocess.run(['go', 'build', '-o', binary, package], cwd=ROOT / module, capture_output=True, text=True)
    if built.returncode != 0:
        raise DriverError(f'go build of {package} failed:\n{built.stderr[-2000:]}')
    return [binary]


class Driver:
    """One driver process and its line protocol."""

    def __init__(self, argv: list[str]):
        self.errors = tempfile.TemporaryFile()  # a file, so a driver that writes many errors does not block
        self.process = subprocess.Popen(argv, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=self.errors)
        try:
            hello = self.read()
            if hello.get('ready') is not True:
                raise DriverError(f'the first line of the driver is not a ready line: {hello!r}')
        except BaseException:
            self.close()
            raise
        self.read_url = hello.get('read_url') or None

    def send(self, message: dict) -> None:
        try:
            self.process.stdin.write(json.dumps(message).encode() + b'\n')
            self.process.stdin.flush()
        except (BrokenPipeError, OSError) as e:
            raise DriverError(f'the driver stopped: {self.stderr()}') from e

    def read(self) -> dict:
        line = self.process.stdout.readline()
        if not line:
            raise DriverError(f'the driver stopped: {self.stderr()}')
        try:
            value = json.loads(line)
        except ValueError as e:
            raise DriverError(f'the driver wrote a line that is not JSON: {line[:200]!r}') from e
        if not isinstance(value, dict):
            raise DriverError(f'the driver wrote a line that is not a JSON object: {line[:200]!r}')
        return value

    def stderr(self) -> str:
        try:
            self.process.wait(timeout=5)  # a driver that stops writes its error first
        except subprocess.TimeoutExpired:
            pass
        self.errors.seek(0)
        return self.errors.read()[-2000:].decode(errors='replace').strip() or 'no error text'

    def request(self, message: dict, validators: dict | None = None) -> dict:
        """Send one command and return its reply. Answer each validator call that comes before the reply."""
        self.send(message)
        while True:
            reply = self.read()
            if 'validate' in reply:
                self.send(decide(reply['validate'], validators or {}))
                continue
            if 'error' in reply:
                raise DriverError(f'the driver gave an error for {message.get("cmd")}: {reply["error"]}')
            return reply

    def post(self, operation: str, request: dict, read_url: str | None = None) -> dict:
        """Call one operation over the network read binding (NET-TRN-1, NET-TRN-3)."""
        url = f'{read_url or self.read_url}/v1/op/{urllib.parse.quote(operation, safe="")}'
        body = json.dumps(request).encode()
        call = urllib.request.Request(url, data=body, method='POST', headers={'Content-Type': 'application/json'})
        try:
            with urllib.request.urlopen(call, timeout=HTTP_TIMEOUT) as response:  # noqa: S310  the URL of the driver
                status, text = response.status, response.read()
        except urllib.error.HTTPError as e:
            e.close()
            raise DriverError(f'the read binding gave HTTP {e.code} for {operation}') from None
        except (urllib.error.URLError, OSError) as e:
            raise DriverError(f'the read binding did not answer for {operation}: {e}') from e
        if status != 200:
            raise DriverError(f'the read binding gave HTTP {status} for {operation}, not 200 (NET-TRN-3)')
        try:
            return json.loads(text)
        except ValueError as e:
            raise DriverError(f'the read binding gave a body that is not JSON for {operation}') from e

    def close(self) -> None:
        if self.process.poll() is None:
            try:
                self.process.stdin.close()
                self.process.wait(timeout=5)
            except (OSError, subprocess.TimeoutExpired):
                self.process.kill()
                self.process.wait()
        for stream in (self.process.stdin, self.process.stdout, self.errors):
            try:
                stream.close()
            except OSError:
                pass


def decide(call, validators: dict) -> dict:
    """The answer line of one validator call (PUB-RCP-2). A validator with no answer gives `no_answer` (PUB-RCP-4)."""
    validate = validators.get(call.get('policy')) if isinstance(call, dict) else None
    if validate is None:
        return {'accepted': False}  # the store has no decision of an unknown policy, so it does not accept
    try:
        answer = validate(call.get('candidate'), call.get('receipt'), call.get('activation'), call.get('expected_heads'))
        if isinstance(answer, dict):
            return {'accepted': True, 'heads': answer}  # PUB-RCP-5
        return {'accepted': answer is True}
    except TimeoutError:
        return {'no_answer': True}


class BackendAdapter:
    """Connect the runner to the Go drivers, or to the Python store for a role that the environment gives it."""

    def __init__(self):
        self.writer = choice('AAVANAM_WRITER', ('backend', 'reference'))
        self.device = choice('AAVANAM_DEVICE', ('go', 'reference'))
        self.http = os.environ.get('AAVANAM_READ_HTTP', '1') != '0'
        self.image_reads = json.loads(os.environ.get('AAVANAM_IMAGE_READ_URLS', '{}'))
        self.clock_advanced = False
        self.validators: dict = {}
        self.profiles: tuple = ()  # the profiles that each store declares (LYR-PRF-1, IDX-PRF-1)
        self.local: dict = {}  # the roles that the Python store has
        self.drivers: dict[str, Driver] = {}  # role -> driver
        self.folder = tempfile.mkdtemp(prefix='aavanam-drivers-')
        atexit.register(self.close)
        try:
            if self.writer == 'backend':
                self.drivers['writer'] = self.drivers['user'] = Driver(command('conform', self.folder))
            if self.device == 'go':
                files = Path(self.folder) / 'device'
                files.mkdir()
                device = Driver(command('device', self.folder) + ['--dir', str(files)])
                self.drivers['device'] = self.drivers['output'] = device
                self.drivers.setdefault('user', device)
            self.open_local()
        except BaseException:
            self.close()
            raise

    def open_local(self) -> None:
        """Make new Python stores for the roles of the reference implementation."""
        if self.writer == 'backend' and self.device == 'go':
            return
        sys.path.insert(0, str(ROOT / 'src'))
        from aavanam import Store  # the standard library only
        debug = bool(os.environ.get('AAVANAM_DEBUG'))
        for store in {id(s): s for s in self.local.values()}.values():
            if store.role != 'output':  # the device store closes its output store
                store.close()
        self.local = {}
        # After `reset`, a store declares no profile (KND-REG-2, RSV-LST-4).
        if self.writer == 'reference':
            self.local['writer'] = Store(debug=debug, profiles=self.profiles)
        if self.device == 'reference':
            device = Store(debug=debug, role='device', profiles=self.profiles)  # with its local output store (BUN-IMP-5)
            self.local['device'], self.local['output'] = device, device.output

    def processes(self) -> list[Driver]:
        return list({id(d): d for d in self.drivers.values()}.values())

    def reset(self) -> None:
        self.validators.clear()
        self.profiles = ()
        self.clock_advanced = False
        for driver in self.processes():
            driver.request({'cmd': 'reset'})
        self.open_local()

    def restore(self, release: str, *, device_read_only=False) -> dict:
        """Make each store from the stored form that a release wrote (MIG-VER-1). Return the context identities
        of each store that has such a form, by the handles of the release. A driver whose storage has no stored
        form, for example the storage in memory, keeps its empty store. The runner calls it after `reset`."""
        folder = ROOT / 'fixtures' / 'releases' / release
        contexts: dict = {}
        forms = {'writer': ('backend', 'postgresql.sql', ('writer',)), 'device': ('device', '', ('device', 'output'))}
        for role, (form, name, stores) in forms.items():
            if role not in self.drivers:
                continue
            message = {'cmd': 'restore', 'path': str(folder / form / name)}
            if role == 'device' and device_read_only:
                message['read_only'] = True
            if self.drivers[role].request(message).get('restored') is True:
                recorded = json.loads((folder / form / 'contexts.json').read_text())
                contexts.update({store: recorded.get(store, {}) for store in stores})
        roles = [role for role in ('writer', 'device') if role in self.local]
        if roles:
            from store_adapter import release_stores  # the files of the reference store of the release
            self.copies = tempfile.mkdtemp(prefix='release-', dir=self.folder)
            self.local, local = release_stores(release, self.copies, self.local, roles, device_read_only=device_read_only)
            contexts.update(local)
        return contexts

    def declare(self, profiles) -> None:
        """Make each store declare the profiles (LYR-PRF-1, IDX-PRF-1). The runner calls it after `reset`, so
        each store is empty. A driver makes new stores for the command `declare`."""
        self.profiles = tuple(profiles)
        if USER_PROFILE in self.profiles:
            if 'user' not in self.drivers:
                raise DriverError('this run has no Go driver, so it has no user store')
            self.drivers['user'].request({'cmd': 'declare', 'profiles': list(profiles)})
            return
        for driver in self.processes():
            driver.request({'cmd': 'declare', 'profiles': list(profiles)})
        self.open_local()

    def advance(self, seconds: int) -> None:
        """Move the clock of each store forward (CTX-LIF-2). After `reset`, each store clock is the system clock:
        a driver puts its clock back, and `open_local` makes new Python stores."""
        self.clock_advanced = True
        for store in {id(s): s for s in self.local.values()}.values():
            store.clock = lambda base=store.clock: base() + timedelta(seconds=seconds)
        for driver in self.processes():
            driver.request({'cmd': 'clock', 'advance': seconds})

    def damage(self, ref: str, store: str = 'writer') -> None:
        if store in self.local:
            from store_adapter import damage_descriptor
            damage_descriptor(self.local[store], ref)
        else:
            self.drivers[store].request({'cmd': 'damage', 'store': store, 'ref': ref})

    def call(self, operation: str, request: dict, store: str = 'writer') -> dict:
        raw = operation == 'import' and isinstance(request.get('bundle'), bytes)
        if store in self.local:
            return self.local[store].call(operation, request['bundle'] if raw else request)  # BUN-RAW-4
        driver = self.drivers[store]
        if raw:
            # BUN-RAW-4: a raw bundle goes to the driver in place of the request. The base64 text is only the test protocol.
            reply = driver.request({'cmd': 'call', 'store': store, 'op': operation,
                                    'raw': base64.b64encode(request['bundle']).decode()}, self.validators)
            if not isinstance(reply.get('result'), dict):
                raise DriverError(f'the driver gave no result for {operation}')
            return reply['result']
        added = any(operation in PROFILE_OPERATIONS.get(profile, ()) for profile in self.profiles)
        if store == 'writer' and self.http and operation not in WRITES and not added:
            read_url = driver.read_url
            # The packaged server uses the system clock. The driver keeps the injected clock of the vector.
            if self.image_reads and not self.clock_advanced:
                declared = ' '.join(sorted(self.profiles))
                if declared not in self.image_reads:
                    raise DriverError(f'AAVANAM_IMAGE_READ_URLS has no read URL for the profiles {list(self.profiles)}')
                read_url = self.image_reads[declared]
            if read_url:
                return driver.post(operation, request, read_url)
        reply = driver.request({'cmd': 'call', 'store': store, 'op': operation, 'request': request}, self.validators)
        if not isinstance(reply.get('result'), dict):
            raise DriverError(f'the driver gave no result for {operation}')
        return reply['result']

    def raw_bundle(self, bundle: dict, store: str = 'writer') -> bytes:
        """The raw form of a bundle from the implementation of the store (BUN-RAW-3)."""
        if store in self.local:
            from aavanam.store import raw_form  # open_local() added src/ to the path
            return raw_form(bundle)
        reply = self.drivers[store].request({'cmd': 'raw_bundle', 'bundle': bundle})
        return base64.b64decode(reply['raw'], validate=True)

    def fingerprint(self, store: str = 'writer') -> str:
        if store in self.local:
            return self.local[store].fingerprint()
        return self.drivers[store].request({'cmd': 'fingerprint', 'store': store})['fingerprint']

    def accept(self, policy, validate) -> None:
        self.validators[policy] = validate
        for store in {id(s): s for s in self.local.values()}.values():
            store.accept(policy, validate, heads=True)  # PUB-RCP-5
        for driver in self.processes():
            driver.request({'cmd': 'accept', 'policy': policy})

    def gate(self, collection) -> None:
        for store in {id(s): s for s in self.local.values()}.values():
            store.gate(collection)  # PUB-GAT-1
        for driver in self.processes():
            driver.request({'cmd': 'gate', 'collection': collection})

    def require_heads(self, collection, names) -> None:
        for store in {id(s): s for s in self.local.values()}.values():
            store.require_heads(collection, names)  # PUB-REQ-1
        for driver in self.processes():
            driver.request({'cmd': 'require_heads', 'collection': collection, 'names': names})

    def section(self, collection, section) -> None:
        if 'writer' in self.local:
            self.local['writer'].section(collection, section)  # PUB-SEC-1: only a writer store
        else:
            self.drivers['writer'].request({'cmd': 'section', 'collection': collection, 'section': section})

    def close(self) -> None:
        for driver in self.processes():
            driver.close()
        self.drivers = {}
        for store in self.local.values():
            if store.role != 'output':
                store.close()
        self.local = {}
        shutil.rmtree(self.folder, ignore_errors=True)
