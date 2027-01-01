# Runs one function in Python, in the same way as run.mjs does in Node.js. See there.
import asyncio
import faulthandler
import importlib.util
import inspect
import io
import json
import os
import selectors
import signal
import socket
import sys
import threading
import time
import traceback
import urllib.parse
from http.server import BaseHTTPRequestHandler

LIMIT = float(os.environ.pop("KERNESS_TIMEOUT"))
IDLE = float(os.environ.pop("KERNESS_IDLE"))
MOST = int(os.environ.pop("KERNESS_CONCURRENCY"))
ENTRY = os.environ.pop("KERNESS_ENTRY")
TRIGGER = "kerness-trigger"  # nobody outside can set it
MAX_BODY = 10 << 20

lock = threading.Lock()
running = {}  # each request with the time when it has to be done
begun = last = time.monotonic()
leaving = False
woken = os.pipe()  # a signal writes to it, also when Python cannot run the function for that signal
loaded = threading.Event()
handle = None
is_broken = False


class Request:
    def __init__(self, method, target, headers, body):
        self.method, self.headers, self.body = method, headers, body
        parts = urllib.parse.urlsplit("//x/" + target.lstrip("/"))
        self.url, self.path = target, urllib.parse.unquote(parts.path)
        self.query = dict(urllib.parse.parse_qsl(parts.query, keep_blank_values=True))

    def text(self):
        return self.body.decode()

    def json(self):
        return json.loads(self.body)


def response(given):
    """Turns what a function returns into a status, headers and bytes: a text, bytes, anything for JSON, or a tuple of that
    with a status and headers."""
    status, headers = None, {}
    if isinstance(given, tuple):
        given, status, headers = (*given, None, None)[:3]
    headers = list(headers.items() if isinstance(headers, dict) else headers or [])
    kind = None
    if given is None:
        body, status = b"", status or 204
    elif isinstance(given, (bytes, bytearray)):
        body, kind = bytes(given), "application/octet-stream"
    elif isinstance(given, str):
        body, kind = given.encode(), "text/plain; charset=utf-8"
    else:
        body, kind = json.dumps(given).encode(), "application/json"
    headers = [(str(name), str(value)) for name, value in headers]
    for name, value in headers:
        # The text of a visitor in a header must not become more headers, or an answer of its own.
        if set("\r\n\0") & set(name + value):
            raise ValueError(f"The header {name!r} has a line break or a zero byte")
        (name + value).encode("latin-1")  # or sending it would fail, when it is too late to say so
    if kind and not any(name.lower() == "content-type" for name, _ in headers):
        headers.append(("Content-Type", kind))
    status = int(status or 200)
    if not 200 <= status <= 599:
        raise ValueError(f"The status {status} is not possible")
    return status, headers, body


def of_wsgi(app):
    """Flask, Django and others."""
    def handle(request):
        path, _, query = request.url.partition("?")
        env = {
            "REQUEST_METHOD": request.method, "SCRIPT_NAME": "", "PATH_INFO": urllib.parse.unquote(path, "latin-1"), "QUERY_STRING": query,
            "SERVER_NAME": request.headers.get("Host", "localhost").split(":")[0], "SERVER_PORT": "80", "SERVER_PROTOCOL": "HTTP/1.1",
            "CONTENT_LENGTH": str(len(request.body)), "CONTENT_TYPE": request.headers.get("Content-Type", ""),
            "wsgi.version": (1, 0), "wsgi.url_scheme": request.headers.get("X-Forwarded-Proto", "http"), "wsgi.input": io.BytesIO(request.body),
            "wsgi.errors": sys.stderr, "wsgi.multithread": True, "wsgi.multiprocess": False, "wsgi.run_once": False,
        }
        for name in request.headers:
            # In env, a "_" looks like the "-" of another header, such as the one of the schedule.
            if "_" in name:
                continue
            env["HTTP_" + name.upper().replace("-", "_")] = ", ".join(request.headers.get_all(name))
        begun = []

        def start(status, headers, error=None):
            begun[:] = [int(status.split()[0]), headers]

        parts = app(env, start)
        try:
            body = b"".join(parts)
        finally:
            if hasattr(parts, "close"):
                parts.close()
        return body, begun[0], begun[1]
    return handle


def load():
    folder = os.path.dirname(ENTRY)
    sys.path.insert(0, folder)
    spec = importlib.util.spec_from_file_location("main", ENTRY)
    module = importlib.util.module_from_spec(spec)
    sys.modules["main"] = module
    spec.loader.exec_module(module)
    if callable(getattr(module, "handler", None)):
        return module.handler
    if callable(getattr(module, "app", None)):
        return of_wsgi(module.app)
    raise RuntimeError('The function needs "def handler(request)", or "app" for WSGI such as Flask')


class Visit(BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    trigger = None
    answered = False

    def log_message(self, *_):
        pass

    def claim(self):
        """Only one may answer: the function, or the clock."""
        with lock:
            was, self.answered = self.answered, True
        return not was

    def reply(self, status, headers, body):
        self.close_connection = True
        self.send_response_only(status)
        for name, value in headers:
            if name.lower() not in ("content-length", "connection"):
                self.send_header(name, value)
        if status >= 200 and status not in (204, 304):
            self.send_header("Content-Length", str(len(body)))
        self.send_header("Connection", "close")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def say(self, status, text):
        self.reply(status, [("Content-Type", "text/plain; charset=utf-8")], text.encode() + b"\n")

    def read(self):
        if "chunked" in self.headers.get("Transfer-Encoding", "").lower():
            body = b""
            while size := int(self.rfile.readline(100).split(b";")[0], 16):
                if len(body) + size > MAX_BODY:
                    return None
                body += self.rfile.read(size)
                self.rfile.readline(10)
            while self.rfile.readline(65536).strip():
                pass
            return body
        size = int(self.headers.get("Content-Length") or 0)
        return None if size < 0 or size > MAX_BODY else self.rfile.read(size)

    def handle_one_request(self):
        self.raw_requestline = self.rfile.readline(65537)
        self.close_connection = True
        if not self.raw_requestline or not self.parse_request():
            return
        loaded.wait()
        try:
            if is_broken:
                raise RuntimeError("The file of the function does not work. Its error is further up")
            try:
                body = self.read()
            except ValueError:
                return self.say(400, "This request is damaged") if self.claim() else None
            if body is None:
                return self.say(413, "This request is too large") if self.claim() else None
            del self.headers[TRIGGER]
            if self.trigger:
                self.headers[TRIGGER] = self.trigger
            given = handle(Request(self.command, self.path, self.headers, body))
            if inspect.isawaitable(given):
                async def wait():
                    return await given
                given = asyncio.run(wait())
            answer = response(given)
        except Exception as error:
            traceback.print_exception(error)
            answer = 500, [("Content-Type", "text/plain; charset=utf-8")], b"This function failed\n"
        if self.claim():
            self.reply(*answer)


def serve(visit, connection):
    global last
    try:
        visit.__init__(connection, ("", 0), None)
    except OSError:
        pass  # the visitor has left
    finally:
        with lock:
            running.pop(visit, None)
            last = time.monotonic()
        connection.close()


def leave(*_):
    global leaving
    leaving = True


def let_go():
    """A process that the function forks is not this one, and a signal for it is not one for this one."""
    signal.set_wakeup_fd(-1)
    signal.signal(signal.SIGTERM, signal.SIG_DFL)


def guard(now):
    """Starts a clock that needs no Python. Code that keeps the lock of Python, such as a slow regular expression, stops all
    threads, also the one that watches. Then this clock ends the process, and says where the function was."""
    with lock:
        end = min([now + LIMIT, *(end for end, _ in running.values())])
    try:
        faulthandler.dump_traceback_later(max(end - now, 0) + 1, exit=True, file=2)
    except RuntimeError:  # the function has used up its threads. Without this clock it may not go on
        print("The function has too many threads, and is started again", file=sys.stderr, flush=True)
        leave()


def watch():
    """Ends what takes too long, and the process when it is time. A thread of Python cannot be stopped, so the process goes,
    after the others are done. The main thread cannot do this, because the file of the function may never let it go."""
    clock = selectors.DefaultSelector()
    clock.register(woken[0], selectors.EVENT_READ)
    while True:
        guard(time.monotonic())
        if clock.select(0.05 if leaving else 0.25) and bytes([signal.SIGTERM]) in os.read(woken[0], 100):
            leave()
        now = time.monotonic()
        with lock:
            late = [(visit, connection) for visit, (end, connection) in running.items() if now > end]
        for visit, connection in late:
            print(f"The function did not answer within {LIMIT:g} seconds", file=sys.stderr, flush=True)
            if visit.claim():
                try:
                    connection.settimeout(1)
                    connection.sendall(b"HTTP/1.1 504 Gateway Timeout\r\nContent-Length: 28\r\nConnection: close\r\n\r\nThis function took too long\n")
                except OSError:
                    pass
            try:
                connection.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            with lock:
                running.pop(visit, None)
            leave()
        with lock:
            is_idle = not running
            if is_idle and now - (last if loaded.is_set() else begun) > (IDLE if loaded.is_set() else LIMIT):
                leave()
        if leaving and is_idle and not any(thread.is_alive() for thread in threads):
            with lock:
                if not running:
                    os._exit(0)  # also when the function has threads that go on


def accept(door, trigger):
    door.setblocking(False)
    refused = {}  # who comes while the function is busy, and when that connection is closed at the latest
    told = set()  # those of them who have the answer
    wait = selectors.DefaultSelector()
    wait.register(door, selectors.EVENT_READ)

    def forget(connection):
        wait.unregister(connection)
        del refused[connection]
        told.discard(connection)
        connection.close()

    def refuse(connection):
        """Needs no thread, or those who are refused could use up all threads."""
        connection.setblocking(False)
        while len(refused) >= 50:
            forget(next(iter(refused)))
        refused[connection] = time.monotonic() + 1
        wait.register(connection, selectors.EVENT_READ)

    def tell(connection):
        """Answers as soon as the request begins to arrive: for the web server on the VPS, an earlier answer is an error. All
        of the request is read, because closing could otherwise take the answer away from its sender."""
        try:
            if not connection.recv(65536):
                return forget(connection)
            if connection not in told:
                told.add(connection)
                connection.send(b"HTTP/1.1 429 Too Many Requests\r\nRetry-After: 1\r\nContent-Length: 22\r\nConnection: close\r\n\r\nThis function is busy\n")
                connection.shutdown(socket.SHUT_WR)
        except OSError:
            forget(connection)

    while not leaving:
        for key, _ in wait.select(0.25):
            connection = key.fileobj
            if connection is not door:
                if connection in refused:
                    tell(connection)
                continue
            try:
                connection, _ = door.accept()
            except (BlockingIOError, ConnectionAbortedError):
                continue
            visit = Visit.__new__(Visit)
            visit.trigger = trigger
            with lock:
                # Whoever has the answer may come back at once, while the thread of that answer still ends. But one that
                # reads slowly keeps its thread, so there is an end to those too.
                is_busy = sum(not one.answered for one in running) >= MOST or len(running) >= 2 * MOST
                if not is_busy:
                    running[visit] = time.monotonic() + LIMIT, connection
            if is_busy:
                refuse(connection)
                continue
            connection.setblocking(True)
            try:
                threading.Thread(target=serve, args=(visit, connection), daemon=True).start()
            except (RuntimeError, MemoryError):  # the function has used up its threads
                with lock:
                    running.pop(visit, None)
                refuse(connection)
        now = time.monotonic()
        for connection in [connection for connection, end in refused.items() if now > end]:
            forget(connection)


def guarded(door, trigger):
    """A door that nobody opens would leave everybody waiting, so the process ends and the next visitor starts a new one."""
    try:
        accept(door, trigger)
    except BaseException as error:
        traceback.print_exception(error)
    leave()


sys.stdout.reconfigure(line_buffering=True)
if sys.argv[1:] == ["check"]:
    load()
    sys.exit()
os.set_blocking(woken[1], False)
signal.set_wakeup_fd(woken[1], warn_on_full_buffer=False)
signal.signal(signal.SIGTERM, leave)
os.register_at_fork(after_in_child=let_go)
threads = [threading.Thread(target=guarded, args=(socket.socket(fileno=3), None))]
if os.environ.get("LISTEN_FDS") == "2":
    threads.append(threading.Thread(target=guarded, args=(socket.socket(fileno=4), "schedule")))
for name in ("LISTEN_FDS", "LISTEN_PID", "LISTEN_FDNAMES"):
    os.environ.pop(name, None)
for thread in threads:
    thread.start()
threading.Thread(target=watch, daemon=True).start()
time.sleep(0.005)  # who waits at the door comes in first, see run.mjs
try:
    handle = load()
except BaseException as error:  # also sys.exit()
    traceback.print_exception(error)
    is_broken = True
last = time.monotonic()
loaded.set()
while True:
    time.sleep(3600)  # the other threads do the rest
