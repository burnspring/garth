"""A login shell on a pseudo-terminal, for the session's terminal.

The shim talks to it over pipes: stdin is what the person types, stdout is
what the terminal draws (escape sequences and all), and fd 3 carries window
sizes, one "rows cols" line per resize. Setting the size on the pty makes the
kernel send SIGWINCH to whatever runs in it, so full-screen programs redraw.
Python's standard library only: no native module in the image.
"""

import fcntl
import os
import pty
import select
import signal
import struct
import sys
import termios


def set_size(fd, rows, cols):
    fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", rows, cols, 0, 0))


def main():
    rows, cols = int(sys.argv[1]), int(sys.argv[2])
    pid, master = pty.fork()
    if pid == 0:
        os.execvp("bash", ["bash", "-l"])
    set_size(master, rows, cols)
    # Non-blocking, and typed input is written in pieces as the pty takes it:
    # a large paste written whole would block while the shell's echo, which
    # nothing is reading meanwhile, fills the other direction.
    os.set_blocking(master, False)
    ctl = 3
    sizes = b""
    pending = b""  # typed input the pty has not taken yet
    inputs = [master, 0, ctl]
    while True:
        try:
            # Past a megabyte not yet taken, stop reading more until it drains.
            reading = [f for f in inputs if f != 0 or len(pending) < 1 << 20]
            ready, writable, _ = select.select(reading, [master] if pending else [], [])
        except InterruptedError:
            continue
        if master in writable:
            try:
                n = os.write(master, pending[:4096])
                pending = pending[n:]
            except BlockingIOError:
                pass
            except OSError:
                break  # the shell exited
        if master in ready:
            try:
                data = os.read(master, 65536)
            except BlockingIOError:
                data = None  # nothing after all
            except OSError:
                break  # the shell exited
            if data == b"":
                break
            if data:
                os.write(1, data)
        if 0 in ready:
            data = os.read(0, 65536)
            if not data:
                inputs.remove(0)
            else:
                pending += data
        if ctl in ready:
            data = os.read(ctl, 4096)
            if not data:
                inputs.remove(ctl)
            sizes += data
            while b"\n" in sizes:
                line, sizes = sizes.split(b"\n", 1)
                try:
                    r, c = (int(x) for x in line.split())
                    set_size(master, max(4, min(r, 500)), max(10, min(c, 1000)))
                except ValueError:
                    pass
    _, status = os.waitpid(pid, 0)
    sys.exit(os.waitstatus_to_exitcode(status) if hasattr(os, "waitstatus_to_exitcode") else 0)


if __name__ == "__main__":
    signal.signal(signal.SIGPIPE, signal.SIG_DFL)
    main()
