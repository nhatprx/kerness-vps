//go:build linux || darwin

package machine

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"vps-control/internal/tunnel"
	"vps-control/internal/usernet"
)

// network passes frames between the card and the outside until ctx ends or the card breaks. Then it closes both and
// returns. hasDatagrams tells the way of the frames. Tests have a simpler one than userNetwork.
type network func(ctx context.Context, card *net.UnixConn, hasDatagrams bool, outside *net.UDPConn) error

func userNetwork(ctx context.Context, card *net.UnixConn, hasDatagrams bool, outside *net.UDPConn) error {
	link := usernet.Stream(card)
	if hasDatagrams {
		link = usernet.Datagrams(card)
	}
	return usernet.Run(ctx, link, usernet.Config{Outside: outside, Inside: tunnel.Port})
}

// times are the ones that the supervisor waits. Tests are shorter.
type times struct {
	settle time.Duration // a virtual machine that cannot start ends within this
	unlock time.Duration // the disk may be locked for a moment after the end of the last one
	proof  time.Duration // it has to live this long before a new share counts
	press  time.Duration // between two tries to press the power button: Ubuntu does not notice it while it starts
	stop   time.Duration // after this the power is cut
	leave  time.Duration // the same when this program has to end
	first  time.Duration // before a virtual machine starts again that ended on its own, then twice as long
	most   time.Duration // and never longer
	calm   time.Duration // when it lived this long, the waiting begins from first
	viewer time.Duration // for a viewer of the console that does not read
}

func usual() times {
	t := times{
		settle: 2 * time.Second, unlock: 15 * time.Second, proof: 20 * time.Second,
		press: 20 * time.Second, stop: 3 * time.Minute, leave: 3 * time.Minute,
		first: 5 * time.Second, most: time.Minute, calm: 5 * time.Minute, viewer: viewerWithin,
	}
	if runtime.GOOS == "darwin" {
		t.leave = 50 * time.Second // launchd kills after 60
	}
	return t
}

var errLeaving = errors.New("This computer is shutting down, or its programs are being updated. Nothing was changed")

// supervisor runs one VPS.
type supervisor struct {
	Settings
	times
	h       hypervisor
	network network
	run     string // the folder for sockets
	console *console

	// Only loop uses these, so that starting, stopping and changing never meet.
	vm      *vm              // nil while there is none
	again   <-chan time.Time // when to start it, or nil
	wait    time.Duration
	has     Share
	outside *net.UDPConn // the port for the first start

	busy sync.Mutex // held while somebody waits for loop
	asks chan ask
	over chan struct{} // closed when loop has ended

	mu  sync.Mutex
	now Status
	pid int // 0 while there is none
}

type ask struct {
	do   func(context.Context) error
	done chan error
}

// Run runs the VPS until ctx ends, and shuts it down then. It returns early only when this computer is not ready for it.
func Run(ctx context.Context, s Settings) error {
	return newSupervisor(s, system, userNetwork, Sockets(s.Name), usual()).serve(ctx)
}

func newSupervisor(s Settings, h hypervisor, n network, run string, t times) *supervisor {
	return &supervisor{
		Settings: s, times: t, h: h, network: n, run: run, console: newConsole(t.viewer),
		wait: t.first, asks: make(chan ask), over: make(chan struct{}),
		now: Status{State: Starting, Port: s.Port, LimitCPU: s.LimitCPU, LimitMemoryGB: s.LimitMemoryGB},
	}
}

func (v *supervisor) serve(ctx context.Context) (err error) {
	if err := v.check(); err != nil {
		return err
	}
	// First of all the port. It also keeps a second supervisor from this VPS.
	if v.outside, err = v.open(); err != nil {
		return err
	}
	syscall.Umask(0o077) // also for the sockets of the hypervisor
	if err := os.MkdirAll(v.run, 0o700); err != nil {
		return err
	}
	stop, err := v.answer()
	if err != nil {
		return err
	}
	defer stop()
	v.has, err = v.share()
	if err != nil {
		log.Printf("Could not read what the VPS had of this computer, so it gets %s: %v", v.has, err)
	}
	v.loop(ctx)
	return nil
}

func (v *supervisor) open() (*net.UDPConn, error) {
	conn, err := net.ListenUDP("udp", &net.UDPAddr{Port: int(v.Port)})
	if errors.Is(err, syscall.EADDRINUSE) {
		return nil, fmt.Errorf("Another program uses UDP port %d of this computer, perhaps WireGuard", v.Port)
	}
	return conn, err
}

func (v *supervisor) loop(ctx context.Context) {
	defer close(v.over)
	_ = v.start(ctx)
	for ctx.Err() == nil {
		var gone, cut <-chan struct{}
		if v.vm != nil {
			gone, cut = v.vm.gone, v.vm.cut
		}
		select {
		case <-ctx.Done():
		case <-v.again:
			_ = v.start(ctx)
		case a := <-v.asks:
			a.done <- a.do(ctx)
		case <-gone:
			v.failed(v.lives(ctx, 0))
		case <-cut:
			v.failed(v.lives(ctx, 0))
		}
	}
	v.halt(ctx)
	v.tell(Stopped, nil)
}

// tell changes what others see.
func (v *supervisor) tell(state string, err error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.now.State, v.now.Error, v.pid = state, "", 0
	if err != nil {
		v.now.Error = err.Error()
	}
	if v.vm != nil {
		v.pid = v.vm.process.Pid
	}
}

func (v *supervisor) status() Status {
	v.mu.Lock()
	defer v.mu.Unlock()
	now := v.now
	if v.pid != 0 {
		now.MemoryUsed = memoryOf(v.pid, now.MemoryGB)
	}
	return now
}

// start starts the VPS. When that fails, it is tried again later.
func (v *supervisor) start(ctx context.Context) error { return v.startWith(ctx, v.has) }

func (v *supervisor) startWith(ctx context.Context, share Share) error {
	v.again = nil
	v.mu.Lock()
	v.now.State, v.now.CPU, v.now.MemoryGB = Starting, share.CPU, share.MemoryGB // and the last error stays until it runs
	v.mu.Unlock()
	for end := time.Now().Add(v.unlock); ; {
		if ctx.Err() != nil {
			return errLeaving
		}
		err := v.endOld(ctx)
		if err == nil {
			err = v.boot(share)
		}
		if err != nil {
			v.failed(err)
			return err
		}
		words := &v.vm.words // lives forgets a virtual machine that has ended
		if err = v.lives(ctx, v.settle); err == nil {
			words.live()
			log.Printf("The VPS runs, with %s", share)
			v.tell(Running, nil)
			return nil
		}
		if !isLocked(words.String()) || time.Now().After(end) {
			v.failed(err)
			return err
		}
		pause(ctx, v.settle/2)
	}
}

// failed plans the next start.
func (v *supervisor) failed(err error) {
	if err == nil { // this program is ending
		return
	}
	log.Printf("%v. It starts again in %s", err, v.wait)
	v.tell(Starting, err)
	v.again = time.After(v.wait)
	v.wait = min(2*v.wait, v.most)
}

// endOld ends virtual machines that a supervisor left behind when it crashed. On Linux systemd does that. launchd does not,
// and two of them on one disk would destroy it, if macOS let them.
func (v *supervisor) endOld(ctx context.Context) error {
	for end := time.Now().Add(v.unlock); ; {
		old, err := v.old()
		if err != nil {
			return fmt.Errorf("Could not look for an old virtual machine: %w", err)
		}
		if len(old) == 0 {
			return nil
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return errors.New("An old virtual machine still has the disk of the VPS")
		}
		for _, pid := range old {
			log.Printf("Ending an old virtual machine that has the disk of the VPS, process %d", pid)
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
		pause(ctx, v.settle/10)
	}
}

// old finds them by the disk. Any user of this computer can write the same words into a command, so only our own ones count.
func (v *supervisor) old() ([]int, error) {
	all, err := processes(v.Hypervisor)
	var old []int
	for pid, command := range all {
		if strings.Contains(command+" ", " "+v.h.disk(v.Settings)+" ") {
			old = append(old, pid)
		}
	}
	return old, err
}

// Commands are the hypervisors that the user of this program runs, with their arguments. For a removal: on macOS a virtual
// machine goes on when its supervisor is killed.
func Commands(hypervisor string) (map[int]string, error) { return processes(hypervisor) }

// vm is one virtual machine that was started.
type vm struct {
	process *os.Process
	began   time.Time
	words   words
	gone    chan struct{} // closed when it has ended, and the port is free
	cut     chan struct{} // closed when its network has ended first
	why     error         // of either, there before the channel is closed
}

func (v *supervisor) boot(share Share) error {
	outside := v.outside
	v.outside = nil
	if outside == nil {
		var err error
		if outside, err = v.open(); err != nil {
			return err
		}
	}
	ours, theirs, err := card(v.h.hasDatagrams())
	if err != nil {
		outside.Close()
		return err
	}
	defer theirs.Close()
	for _, name := range []string{"tty.sock", "qmp.sock", "vfkit.sock"} {
		_ = os.Remove(filepath.Join(v.run, name))
	}
	m := &vm{began: time.Now(), gone: make(chan struct{}), cut: make(chan struct{})}
	cmd := exec.Command(v.Hypervisor, v.h.args(v.Settings, share, v.run)...)
	cmd.ExtraFiles, cmd.Stderr, cmd.WaitDelay = []*os.File{theirs}, &m.words, time.Second
	// Signals for this program must not reach it: they would pull the plug.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	open, err := v.h.console(cmd, v.run)
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		ours.Close()
		outside.Close()
		return fmt.Errorf("Could not start the virtual machine: %w", err)
	}
	m.process = cmd.Process
	hasEnded := attend(cmd.Process.Pid)

	ctx, cancel := context.WithCancel(context.Background())
	var parts sync.WaitGroup
	broken := make(chan error, 1)
	parts.Go(func() { broken <- v.network(ctx, ours, v.h.hasDatagrams(), outside) })
	parts.Go(func() { v.console.follow(ctx, open) })
	ended := make(chan error, 1)
	go func() {
		err := cmd.Wait()
		hasEnded()
		ended <- err
	}()
	go func() {
		defer close(m.gone)
		defer parts.Wait()
		defer cancel()
		select {
		case err = <-ended:
		case network := <-broken:
			// The cable also breaks when the virtual machine ends.
			select {
			case err = <-ended:
			case <-time.After(v.settle):
				m.why = fmt.Errorf("The network of the VPS ended: %w", network)
				close(m.cut)
				<-ended
				return
			}
		}
		if err == nil {
			m.why = errors.New("The VPS was shut down")
		} else {
			m.why = errors.New(strings.TrimSuffix(fmt.Sprintf("The virtual machine ended, %v: %s", err, m.words.String()), ": "))
		}
	}()
	v.vm = m
	return nil
}

// lives waits until the virtual machine has lived for d more, or ctx ends. Otherwise there is none any more, and it returns
// why.
func (v *supervisor) lives(ctx context.Context, d time.Duration) error {
	m := v.vm
	select {
	case <-m.gone:
	case <-m.cut:
		v.halt(ctx)
	default:
		select {
		case <-m.gone:
		case <-m.cut:
			v.halt(ctx)
		case <-ctx.Done():
			return nil
		case <-time.After(d):
			return nil
		}
	}
	v.vm = nil
	if time.Since(m.began) > v.calm {
		v.wait = v.first
	}
	return m.why
}

// halt shuts the VPS down. Ubuntu gets the time that it needs for it, but not for ever.
func (v *supervisor) halt(ctx context.Context) {
	m := v.vm
	if m == nil {
		return
	}
	v.tell(Stopping, nil)
	defer func() { v.vm = nil }()
	end := time.Now().Add(v.stop)
	kill := time.NewTimer(v.stop)
	defer kill.Stop()
	leaving, button := ctx.Done(), time.After(0)
	for said := false; ; {
		select {
		case <-m.gone:
			return
		case <-leaving:
			leaving = nil
			if soon := time.Now().Add(v.leave); soon.Before(end) {
				kill.Reset(v.leave)
			}
		case <-button:
			within, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			err := v.h.shutdown(within, v.run)
			cancel()
			button = time.After(v.press)
			if err != nil {
				button = time.After(v.settle / 2)
				if !said {
					log.Printf("Could not tell the VPS to shut down, and keeps trying: %v", err)
					said = true
				}
			}
		case <-kill.C:
			log.Print("The VPS does not shut down, so its power is cut")
			_ = m.process.Kill()
			<-m.gone
			return
		}
	}
}

func (v *supervisor) stopVPS(ctx context.Context) error {
	v.halt(ctx)
	v.again, v.wait = nil, v.first
	log.Print("The VPS is off")
	v.tell(Stopped, nil)
	return nil
}

func (v *supervisor) startVPS(ctx context.Context) error {
	if v.vm != nil {
		return nil
	}
	v.wait = v.first
	return v.start(ctx)
}

// change gives the VPS another share of this computer. A share that it cannot start with is never the one on the disk, so
// nothing can leave the owner without a VPS.
func (v *supervisor) change(ctx context.Context, want Share) error {
	if want == v.has {
		return nil
	}
	file := v.path("share.json")
	if err := write(file+".new", want); err != nil {
		return fmt.Errorf("Could not save the change: %w", err)
	}
	defer os.Remove(file + ".new")
	if v.vm != nil || v.again != nil {
		log.Printf("The VPS restarts, to have %s", want)
		v.halt(ctx)
		if ctx.Err() != nil {
			return errLeaving
		}
		v.wait = v.first
		err := v.startWith(ctx, want)
		if err == nil {
			err = v.lives(ctx, v.proof)
		}
		if ctx.Err() != nil {
			return errLeaving
		}
		if err != nil {
			log.Printf("The VPS cannot run with %s, so it gets back what it had: %v", want, err)
			v.wait = v.first
			if back := v.start(ctx); back != nil {
				return fmt.Errorf("The VPS cannot run with %s: %w. With what it had before, it does not start either, and keeps trying: %w", want, err, back)
			}
			return fmt.Errorf("The VPS cannot run with %s, so it has %s as before: %w", want, v.has, err)
		}
	}
	v.has = want
	v.mu.Lock()
	v.now.CPU, v.now.MemoryGB = want.CPU, want.MemoryGB
	v.mu.Unlock()
	if err := replace(file+".new", file); err != nil {
		return fmt.Errorf("The VPS has %s until this computer restarts. Could not save it: %w", want, err)
	}
	return nil
}

// replace is safe from a power cut when it returns.
func replace(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return err
	}
	folder, err := os.Open(filepath.Dir(to))
	if err != nil {
		return err
	}
	return errors.Join(folder.Sync(), folder.Close())
}

func pause(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// words is what the hypervisor says. The end of it is the reason when it fails. Once the VPS runs it also goes to the log;
// before, that would only say the same thing again for each try.
type words struct {
	mu     sync.Mutex
	text   []byte
	isLive bool
}

func (w *words) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.text = append(w.text, b...)
	w.text = w.text[max(0, len(w.text)-1000):]
	if w.isLive {
		_, _ = log.Writer().Write(b)
	}
	return len(b), nil
}

func (w *words) live() {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, _ = log.Writer().Write(w.text)
	w.isLive = true
}

func (w *words) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return strings.TrimSpace(string(w.text))
}

// card makes both ends of the network cable: ours, and the file for the virtual machine.
func card(hasDatagrams bool) (*net.UnixConn, *os.File, error) {
	kind := syscall.SOCK_STREAM
	if hasDatagrams {
		kind = syscall.SOCK_DGRAM
	}
	syscall.ForkLock.RLock() // macOS cannot make them private in one step
	pair, err := syscall.Socketpair(syscall.AF_UNIX, kind, 0)
	if err == nil {
		syscall.CloseOnExec(pair[0])
		syscall.CloseOnExec(pair[1])
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, nil, err
	}
	if hasDatagrams {
		// The sizes that Apple advises. usernet sets them for our end only, and vfkit leaves its own as it is. macOS would have
		// room for 4 KB there, two frames, and that makes everything that comes to the VPS slow.
		_ = syscall.SetsockoptInt(pair[1], syscall.SOL_SOCKET, syscall.SO_SNDBUF, 1<<20)
		_ = syscall.SetsockoptInt(pair[1], syscall.SOL_SOCKET, syscall.SO_RCVBUF, 4<<20)
	}
	ours, theirs := os.NewFile(uintptr(pair[0]), "card"), os.NewFile(uintptr(pair[1]), "card of the VPS")
	defer ours.Close()
	conn, err := net.FileConn(ours)
	if err != nil {
		theirs.Close()
		return nil, nil, err
	}
	return conn.(*net.UnixConn), theirs, nil
}
