#!/usr/bin/env python3
"""Record a raw freebuff pty session for the opencola VT fixtures.

opencola never shows freebuff's screen, it reconstructs it from this byte
stream, so the fixtures under tests/captures are the regression material for
cmd/vt.go and the transcript extractor.

    python3 tests/tools/capture_freebuff.py <workdir> "<prompt>" <seconds> <out.raw>

Notes learned the hard way:
  * a first bare CR dismisses the "Freebuff is already running" take-over dialog
  * the prompt text and its Enter must be written separately, a couple of
    seconds apart, or the TUI keeps the text in the box without submitting
"""
import os, pty, select, sys, time, signal, fcntl, termios, struct

ROWS, COLS = 200, 100

cwd, prompt, dur, outp = sys.argv[1], sys.argv[2], float(sys.argv[3]), sys.argv[4]
out = open(outp, "wb")

pid, fd = pty.fork()
if pid == 0:
    os.chdir(cwd)
    os.environ["TERM"] = "xterm-256color"
    os.execvp("freebuff", ["freebuff", "--cwd", cwd])
    os._exit(1)

fcntl.ioctl(fd, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))

start = time.time()
steps = [(5.0, b"\r"), (9.0, prompt.encode()), (11.5, b"\r")]
while time.time() - start < dur:
    r, _, _ = select.select([fd], [], [], 0.2)
    if r:
        try:
            data = os.read(fd, 65536)
        except OSError:
            break
        if not data:
            break
        out.write(data)
        out.flush()
    while steps and time.time() - start > steps[0][0]:
        os.write(fd, steps[0][1])
        steps.pop(0)

os.kill(pid, signal.SIGKILL)
out.close()
