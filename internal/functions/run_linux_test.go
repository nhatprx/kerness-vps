package functions

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// runner is one function that runs as under systemd: the test holds the doors, and starts it when it has ended.
type runner struct {
	t       *testing.T
	command []string
	env     []string
	doors   [2]*os.File
	address [2]string
	log     *safe
	process *exec.Cmd
	ended   chan error
}

type safe struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *safe) Write(p []byte) (int, error) { s.mu.Lock(); defer s.mu.Unlock(); return s.b.Write(p) }
func (s *safe) String() string              { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }

func newRunner(t *testing.T, kind, code string, env ...string) *runner {
	t.Helper()
	name, program, script := "index.mjs", "node", "run.mjs"
	if kind == "python" {
		name, program, script = "main.py", "python3", "run.py"
	}
	if _, err := exec.LookPath(program); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatal(err)
		}
		t.Skip("needs " + program)
	}
	entry := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(entry, []byte(code), 0o600); err != nil {
		t.Fatal(err)
	}
	script, err := filepath.Abs(script)
	if err != nil {
		t.Fatal(err)
	}
	r := &runner{t: t, command: []string{program, script}, log: &safe{}}
	r.env = append(append(os.Environ(), "KERNESS_ENTRY="+entry, "KERNESS_TIMEOUT=2", "KERNESS_IDLE=60", "KERNESS_CONCURRENCY=3", "LISTEN_FDS=2"), env...)
	for i := range r.doors {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		r.address[i] = l.Addr().String()
		if r.doors[i], err = l.(*net.TCPListener).File(); err != nil {
			t.Fatal(err)
		}
		l.Close()
		t.Cleanup(func() { r.doors[i].Close() })
	}
	t.Cleanup(func() {
		if r.process != nil {
			r.process.Process.Kill()
			<-r.ended
		}
		if t.Failed() {
			t.Log(r.log)
		}
	})
	return r
}

func (r *runner) start() {
	r.t.Helper()
	r.process = exec.Command(r.command[0], r.command[1:]...)
	r.process.Env, r.process.Stdout, r.process.Stderr, r.process.ExtraFiles = r.env, r.log, r.log, r.doors[:]
	if err := r.process.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.ended = make(chan error, 1)
	go func(p *exec.Cmd, ended chan error) { ended <- p.Wait(); close(ended) }(r.process, r.ended)
}

func (r *runner) end(within time.Duration) error {
	r.t.Helper()
	select {
	case err := <-r.ended:
		return err
	case <-time.After(within):
		r.t.Fatal("it does not end")
		return nil
	}
}

func (r *runner) ask(method, path, body string, headers ...string) (int, string, http.Header) {
	r.t.Helper()
	status, text, header, err := r.try(r.address[0], method, path, body, headers...)
	if err != nil {
		r.t.Errorf("%s %s: %v", method, path, err)
	}
	return status, text, header
}

func (r *runner) try(address, method, path, body string, headers ...string) (int, string, http.Header, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, method, "http://"+address+path, strings.NewReader(body))
	if err != nil {
		return 0, "", nil, err
	}
	for i := 0; i < len(headers); i += 2 {
		q.Header.Add(headers[i], headers[i+1])
	}
	a, err := http.DefaultTransport.RoundTrip(q)
	if err != nil {
		return 0, "", nil, err
	}
	defer a.Body.Close()
	raw, err := io.ReadAll(a.Body)
	return a.StatusCode, string(raw), a.Header, err
}

func (r *runner) want(method, path, body string, status int, text string) {
	r.t.Helper()
	if got, said, _ := r.ask(method, path, body); got != status || !strings.Contains(said, text) {
		r.t.Errorf("%s %s: %d %q, want %d %q", method, path, got, said, status, text)
	}
}

var samples = map[string]string{
	"node": `
import { setTimeout as wait } from 'node:timers/promises'
console.log('loaded')
export default async request => {
  const url = new URL(request.url)
  switch (url.pathname) {
    case '/echo': return new Response(request.method + ' ' + url.searchParams.get('q') + ' ' + await request.text(), { status: 201, headers: [['x-a', 'b'], ['set-cookie', 'a=1'], ['set-cookie', 'b=2']] })
    case '/json': return { got: await request.json() }
    case '/nothing': return
    case '/env': return Object.keys(process.env).filter(n => n.startsWith('KERNESS') || n.startsWith('LISTEN')).join() + process.env.MINE
    case '/trigger': return String(request.headers.get('kerness-trigger'))
    case '/throw': throw new Error('a secret of the log')
    case '/wait': await wait(1000); return 'waited'
    case '/late': await wait(60000); return 'late'
    case '/loop': for (;;);
    case '/pid': return String(process.pid)
  }
  return new Response('not here', { status: 404 })
}`,
	"python": `
import os, time
print("loaded")
def handler(request):
    match request.path:
        case "/echo": return request.method + " " + request.query.get("q", "") + " " + request.text(), 201, [("x-a", "b"), ("set-cookie", "a=1"), ("set-cookie", "b=2")]
        case "/json": return {"got": request.json()}
        case "/nothing": return None
        case "/env": return ",".join(n for n in os.environ if n.startswith(("KERNESS", "LISTEN"))) + os.environ["MINE"]
        case "/trigger": return str(request.headers.get("kerness-trigger"))
        case "/throw": raise ValueError("a secret of the log")
        case "/wait": time.sleep(1); return "waited"
        case "/late": time.sleep(60); return "late"
        case "/loop":
            while True: pass
        case "/pid": return str(os.getpid())
    return "not here", 404
`,
}

func each(t *testing.T, test func(t *testing.T, kind string)) {
	for kind := range samples {
		t.Run(kind, func(t *testing.T) { t.Parallel(); test(t, kind) })
	}
}

func TestRequests(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind], "MINE=mine")
		r.start()
		r.want("POST", "/echo?q=a%20b", "body", 201, "POST a b body")
		if _, _, header := r.ask("GET", "/echo?q=", ""); header.Get("X-A") != "b" || len(header.Values("Set-Cookie")) != 2 {
			t.Errorf("headers: %v", header)
		}
		r.want("POST", "/json", `{"a":[1]}`, 200, `{"got"`)
		r.want("GET", "/nothing", "", 204, "")
		if _, text, _ := r.ask("GET", "/env", ""); text != "mine" {
			t.Errorf("the function sees %q", text)
		}
		r.want("GET", "//elsewhere/echo", "", 404, "not here")
		if status, text, _ := r.ask("HEAD", "/echo", ""); status != 201 || text != "" {
			t.Errorf("HEAD: %d %q", status, text)
		}
		if status, text, _ := r.ask("GET", "/throw", ""); status != 500 || strings.Contains(text, "secret") {
			t.Errorf("a failure: %d %q", status, text)
		}
		for i := 0; i < 100 && !strings.Contains(r.log.String(), "a secret of the log"); i++ {
			time.Sleep(20 * time.Millisecond) // the log comes on a way of its own
		}
		if !strings.Contains(r.log.String(), "a secret of the log") {
			t.Error("the log does not have the failure")
		}
	})
}

// Only what comes through the second door is from the schedule.
func TestTrigger(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind])
		r.start()
		if _, text, _ := r.ask("GET", "/trigger", "", "Kerness-Trigger", "schedule", "KERNESS-TRIGGER", "schedule"); text == "schedule" {
			t.Error("a visitor can say that he is the schedule")
		}
		if _, text, _, err := r.try(r.address[1], "POST", "/trigger", "", "Kerness-Trigger", "other"); text != "schedule" {
			t.Errorf("the schedule: %q %v", text, err)
		}
	})
}

func TestTooMany(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind])
		r.start()
		r.want("GET", "/pid", "", 200, "")
		var all sync.WaitGroup
		var mu sync.Mutex
		count := map[int]int{}
		for range 5 {
			all.Go(func() {
				status, _, _ := r.ask("POST", "/wait", "some")
				mu.Lock()
				count[status]++
				mu.Unlock()
			})
		}
		all.Wait()
		if count[200] != 3 || count[429] != 2 {
			t.Errorf("the answers: %v", count)
		}
		r.want("GET", "/wait", "", 200, "waited")
	})
}

// What takes too long gets an end, and so does what it leaves running. Who came at the same time still gets an answer.
func TestTooLong(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind])
		r.start()
		begun := time.Now()
		var other sync.WaitGroup
		other.Go(func() { time.Sleep(1500 * time.Millisecond); r.want("GET", "/wait", "", 200, "waited") })
		r.want("GET", "/late", "", 504, "took too long")
		if took := time.Since(begun); took > 4*time.Second {
			t.Errorf("it took %s", took)
		}
		other.Wait()
		r.end(5 * time.Second)
		r.start()
		r.want("GET", "/pid", "", 200, "")
	})
}

func TestLoop(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind])
		r.start()
		_, _, _, _ = r.try(r.address[0], "GET", "/loop", "")
		r.end(5 * time.Second)
		r.start()
		r.want("GET", "/pid", "", 200, "")
	})
}

// Who comes while it ends waits at the door, and is answered by the next one.
func TestNobodyIsLost(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind], "KERNESS_IDLE=0.3")
		stop, stopped := make(chan struct{}), make(chan int)
		r.start()
		go func() {
			starts := 1
			for {
				select {
				case <-stop:
					stopped <- starts
					return
				case err := <-r.ended:
					if err != nil {
						t.Errorf("it ended with %v", err)
					}
					r.start()
					starts++
				}
			}
		}()
		for i := range 25 {
			r.want("GET", "/pid", "", 200, "")
			time.Sleep(time.Duration(280+i*3) * time.Millisecond)
			if i%5 == 4 { // long enough on any computer, so that it ends a few times
				time.Sleep(time.Second)
			}
		}
		close(stop)
		if starts := <-stopped; starts < 3 {
			t.Errorf("it started %d times, so this says nothing", starts)
		}
	})
}

// An update lets those finish who are being answered.
func TestStop(t *testing.T) {
	each(t, func(t *testing.T, kind string) {
		r := newRunner(t, kind, samples[kind])
		r.start()
		r.want("GET", "/pid", "", 200, "")
		var one sync.WaitGroup
		one.Go(func() { r.want("GET", "/wait", "", 200, "waited") })
		time.Sleep(400 * time.Millisecond)
		r.process.Process.Signal(syscall.SIGTERM)
		one.Wait()
	})
}

// A file that does not work is the answer, and no reason to start again and again.
func TestBrokenCode(t *testing.T) {
	for kind, codes := range map[string][]string{
		"node":   {"export default 5", "throw new Error('oh')", "export default (", "import 'missing'"},
		"python": {"x = 5", "raise ValueError('oh')", "def (", "import missing"},
	} {
		for i, code := range codes {
			t.Run(fmt.Sprint(kind, i), func(t *testing.T) {
				t.Parallel()
				r := newRunner(t, kind, code)
				r.start()
				r.want("GET", "/", "", 500, "failed")
				r.want("GET", "/", "", 500, "failed")
				r.check(false)
			})
		}
	}
}

func (r *runner) check(isGood bool) {
	r.t.Helper()
	check := exec.Command(r.command[0], append(r.command[1:], "check")...)
	check.Env = r.env
	said, err := check.CombinedOutput()
	if exit := new(exec.ExitError); isGood && err != nil || !isGood && !errors.As(err, &exit) || len(said) == 0 && !isGood {
		r.t.Errorf("the check: %v %s", err, said)
	}
}

func TestOtherForms(t *testing.T) {
	for name, one := range map[string][2]string{
		"fetch":    {"node", "export default { text: 'hello', async fetch() { return new Response(this.text) } }"},
		"async":    {"python", "async def handler(request):\n    return b'hello'"},
		"wsgi":     {"python", "def app(env, start):\n    start('200 OK', [('X-Path', env['PATH_INFO'])])\n    return [b'hello']"},
		"streamed": {"node", "export default () => new Response(new ReadableStream({ start(c) { c.enqueue(new TextEncoder().encode('hel')); setTimeout(() => { c.enqueue(new TextEncoder().encode('lo')); c.close() }, 100) } }))"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t, one[0], one[1])
			r.start()
			r.want("GET", "/a", "", 200, "hello")
			r.check(true)
		})
	}
}

// A slow regular expression keeps the lock of Python, so nothing that is written in Python can end it.
const stuck = `
import os, re, threading, time
slow = lambda: re.match(r"(a+)+$", "a" * 60 + "b")
`

func TestCodeThatHoldsPython(t *testing.T) {
	for name, one := range map[string][2]string{
		"call":              {"", "slow()"},
		"import":            {"slow()", ""},
		"import that waits": {"time.sleep(600)", ""},
		"import that loops": {"while True: pass", ""},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRunner(t, "python", stuck+one[0]+"\ndef handler(request):\n    "+one[1]+"\n    return 'hello'\n")
			r.start()
			_, _, _, _ = r.try(r.address[0], "GET", "/", "")
			r.end(6 * time.Second)
			// An update, or the function is deleted.
			r.start()
			time.Sleep(time.Second)
			if one[0] == "" {
				go r.try(r.address[0], "GET", "/", "")
				time.Sleep(300 * time.Millisecond)
			}
			r.process.Process.Signal(syscall.SIGTERM)
			r.end(5 * time.Second)
		})
	}
}

// A file that never ends at its start is ended also when nobody waits for it any more.
func TestImportWithoutVisitors(t *testing.T) {
	r := newRunner(t, "python", "import time\ntime.sleep(600)\n")
	r.start()
	r.end(5 * time.Second)
}

func TestMoreThanThereIsRoomFor(t *testing.T) {
	r := newRunner(t, "python", `
import threading, time
start = threading.Thread.start
count = []
def counted(self):
    count.append(1)
    if broken: raise RuntimeError("can't start new thread")
    start(self)
threading.Thread.start = counted
broken = False
def handler(request):
    global broken
    if request.path == "/wait": time.sleep(1)
    if request.path == "/break": broken = True
    return str(len(count))
`)
	r.start()
	r.want("GET", "/", "", 200, "") // its own thread can be older than the file of the function
	_, before, _ := r.ask("GET", "/", "")
	begun, _ := strconv.Atoi(before)
	var all sync.WaitGroup
	for range 3 {
		all.Go(func() { r.want("GET", "/wait", "", 200, "") })
	}
	time.Sleep(300 * time.Millisecond)
	for range 20 {
		r.want("POST", "/", strings.Repeat("x", 300000), 429, "busy")
	}
	all.Wait()
	r.want("GET", "/", "", 200, strconv.Itoa(begun+4)) // those who were refused had no thread

	// More than the three that may run: if one that could not start would count for ever, the last ones would wait.
	r.want("GET", "/break", "", 200, strconv.Itoa(begun+5))
	for range 5 {
		r.want("GET", "/", "", 429, "busy")
	}
	r.process.Process.Signal(syscall.SIGTERM)
	if err := r.end(3 * time.Second); err != nil {
		t.Error(err)
	}
}

// A door that nobody opens any more would leave everybody waiting.
func TestDoorThatBreaks(t *testing.T) {
	r := newRunner(t, "python", `
import socket
def accept(self):
    raise OSError(24, "Too many open files")
def handler(request):
    if request.path == "/break": socket.socket.accept = accept
    return "hello"
`)
	r.start()
	r.want("GET", "/break", "", 200, "hello")
	var next sync.WaitGroup
	next.Go(func() { r.want("GET", "/", "", 200, "hello") })
	r.end(5 * time.Second)
	r.start()
	next.Wait()
}

// What a visitor sends cannot look like a header of the VPS, and what a function returns cannot become more headers.
func TestHeadersOfPython(t *testing.T) {
	r := newRunner(t, "python", `
def app(env, start):
    start("200 OK", [("X", "y")])
    return [(env.get("HTTP_KERNESS_TRIGGER", "nobody") + env.get("HTTP_A_B", "-")).encode()]
`)
	r.start()
	if _, text, _ := r.ask("GET", "/", "", "Kerness_trigger", "schedule", "A_B", "x", "A-B", "y"); text != "nobodyy" {
		t.Errorf("a visitor can say that he is the schedule: %q", text)
	}
	if _, text, _, err := r.try(r.address[1], "GET", "/", "", "Kerness_Trigger", "x"); text != "schedule-" {
		t.Errorf("%q %v", text, err)
	}
	r = newRunner(t, "python", `
def handler(request):
    bad = request.query["x"]
    return ("x", 200, {"X-Name": bad}) if request.path == "/value" else ("x", 200, {bad: "x"}) if request.path == "/name" else ("x", int(bad), {})
`)
	r.start()
	for _, bad := range []string{"a%0d%0aSet-Cookie:%20a=1", "a%0aSet-Cookie:%20a=1", "a%0db", "a%00b", "%e2%82%ac"} {
		for _, path := range []string{"/value?x=", "/name?x="} {
			if status, _, header := r.ask("GET", path+bad, ""); status != 500 || header.Get("Set-Cookie") != "" {
				t.Errorf("%s%s: %d %v", path, bad, status, header)
			}
		}
	}
	r.want("GET", "/value?x=%c3%a9", "", 200, "x")
	r.want("GET", "/status?x=99", "", 500, "failed")
}

// A process of the function that gets an end does not end the function.
func TestProcessOfTheFunction(t *testing.T) {
	r := newRunner(t, "python", `
import os, signal, time
def handler(request):
    child = os.fork()
    if not child:
        time.sleep(60)
        os._exit(0)
    time.sleep(0.2)
    os.kill(child, signal.SIGTERM)
    return str(os.waitpid(child, 0)[1])
`)
	r.start()
	r.want("GET", "/", "", 200, "15")
	time.Sleep(600 * time.Millisecond)
	select {
	case err := <-r.ended:
		t.Errorf("it ended: %v", err)
	default:
	}
}

// The web server on the VPS takes an answer that comes before its request for an error.
func TestBusyAnswerComesAfterTheRequest(t *testing.T) {
	r := newRunner(t, "python", samples["python"], "KERNESS_CONCURRENCY=1")
	r.start()
	r.want("GET", "/pid", "", 200, "")
	var one sync.WaitGroup
	one.Go(func() { r.want("GET", "/wait", "", 200, "waited") })
	time.Sleep(300 * time.Millisecond)
	c, err := net.Dial("tcp", r.address[0])
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	said := make([]byte, 100)
	c.SetReadDeadline(time.Now().Add(300 * time.Millisecond))
	if n, err := c.Read(said); !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Errorf("before the request: %q %v", said[:n], err)
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.WriteString(c, "GET / HTTP/1.1\r\nHost: x\r\n\r\n")
	if n, err := c.Read(said); !strings.HasPrefix(string(said[:n]), "HTTP/1.1 429 ") {
		t.Errorf("%q %v", said[:n], err)
	}
	one.Wait()
}
