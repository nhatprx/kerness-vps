# Keeps an interactive claude open. The arguments are what claude gets.
# SIGUSR1 presses Enter, SIGTERM kills claude hard.
import fcntl, os, pty, select, signal, struct, sys, termios

parent = os.getppid()
pid, fd = pty.fork()
if pid == 0:
    os.environ['TERM'] = 'xterm-256color'
    os.execvp('claude', ['claude', '--permission-mode', 'default', *sys.argv[1:]])
fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack('HHHH', 40, 100, 0, 0))


def end(*_):
    os.kill(pid, signal.SIGKILL)
    os._exit(0)


signal.signal(signal.SIGTERM, end)
signal.signal(signal.SIGUSR1, lambda *_: os.write(fd, b'\r'))
while True:
    if os.getppid() != parent:
        end()
    if not select.select([fd], [], [], .2)[0]:
        continue
    try:
        data = os.read(fd, 65536)
    except OSError:
        break
    if not data:
        break
    if b'\x1b[c' in data:
        os.write(fd, b'\x1b[?62c')
