# Runs one function in Python, in the same way as run.mjs does in Node.js. See there.
import asyncio
import importlib.util
import inspect
import io
import json
import os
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
last = time.monotonic()
leaving = False
loaded = threading.Event()
handle = None
problem = None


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
    if kind and not any(name.lower() == "content-type" for name, _ in headers):
        headers.append(("Content-Type", kind))
    return status or 200, headers, body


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
                self.send_header(name, str(value))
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
            if problem:
                raise problem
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


def serve(visit, connection, is_busy):
    global last
    try:
        if is_busy:
            # Without reading the request, closing could take the answer away from its sender.
            connection.sendall(b"HTTP/1.1 429 Too Many Requests\r\nRetry-After: 1\r\nContent-Length: 22\r\nConnection: close\r\n\r\nThis function is busy\n")
            connection.shutdown(socket.SHUT_WR)
            connection.settimeout(1)
            while connection.recv(65536):
                pass
        else:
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


def watch():
    """Ends what takes too long. A thread of Python cannot be stopped, so the process goes, after the others are done."""
    while True:
        time.sleep(0.25)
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


def accept(door, trigger):
    door.settimeout(0.25)
    while not leaving:
        try:
            connection, _ = door.accept()
        except TimeoutError:
            continue
        connection.settimeout(None)
        visit = Visit.__new__(Visit)
        visit.trigger = trigger
        with lock:
            is_busy = len(running) >= MOST
            if not is_busy:
                running[visit] = time.monotonic() + LIMIT, connection
        threading.Thread(target=serve, args=(visit, connection, is_busy), daemon=True).start()


sys.stdout.reconfigure(line_buffering=True)
if sys.argv[1:] == ["check"]:
    load()
    sys.exit()
signal.signal(signal.SIGTERM, leave)
threads = [threading.Thread(target=accept, args=(socket.socket(fileno=3), None))]
if os.environ.get("LISTEN_FDS") == "2":
    threads.append(threading.Thread(target=accept, args=(socket.socket(fileno=4), "schedule")))
for name in ("LISTEN_FDS", "LISTEN_PID", "LISTEN_FDNAMES"):
    os.environ.pop(name, None)
threading.Thread(target=watch, daemon=True).start()
for thread in threads:
    thread.start()
time.sleep(0.005)  # who waits at the door comes in first, see run.mjs
try:
    handle = load()
except Exception as error:
    traceback.print_exception(error)
    problem = error
loaded.set()
while not leaving:
    time.sleep(0.25)
    with lock:
        if not running and time.monotonic() - last > IDLE:
            leaving = True
for thread in threads:
    thread.join()
while running:
    time.sleep(0.05)
os._exit(0)  # also when the function has threads that go on
