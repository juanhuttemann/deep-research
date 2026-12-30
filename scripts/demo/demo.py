#!/usr/bin/env python3
"""Records and cuts the run in the README's demo.gif (see demo.tape).

demo.py record DIR   run ./drsh in a 113x39 terminal, from the empty DIR/work,
                     and keep its output in DIR/cap.json. One real run: it
                     spends that run's model requests, and a planner call to
                     refine its plan.
demo.py cut DIR      re-time DIR/cap.json into DIR/demo.tty and DIR/demo.timing
                     for scriptreplay.

Both leave what drsh wrote alone. The cut changes the delays, sped up where
nothing but a clock moves, and shows the finished report as three screens (the
run's header, the answer, the first section with a table) instead of letting it
scroll past; the parts between them are not shown. The third starts at the
section's heading, or at the table when both do not fit in one screen.
"""
import base64
import fcntl
import json
import os
import pty
import re
import select
import signal
import struct
import sys
import termios
import time

QUESTION = "How do mixture-of-experts LLMs cut inference cost?"
CHANGE = "compare with quantization too"
ROWS, COLS = 39, 113
TABLE_ROWS = 26  # of the report, on the screen that shows its table
CSI = re.compile(r"\x1b\[[0-9;?]*[A-Za-z]")
LEFT_ALT = b"\x1b[?1049l"  # the live frame is over; the report follows
CLEAR = b"\x1b[2J\x1b[H"


class Session:
    def __init__(self, work):
        self.pid, self.fd = pty.fork()
        if self.pid == 0:
            drsh = os.path.join(os.path.dirname(os.path.abspath(__file__)), "../../drsh")
            os.chdir(work)
            # Not the user's history: the start screen must not offer it, and
            # the demo's run must not join it.
            os.environ.update(TERM="xterm-256color", COLORTERM="truecolor",
                              DEEP_RESEARCH_DATA_FILE=os.path.join(work, "../data.jsonl"))
            os.execv(drsh, ["drsh"])
        fcntl.ioctl(self.fd, termios.TIOCSWINSZ, struct.pack("HHHH", ROWS, COLS, 0, 0))
        self.start, self.rec, self.text, self.marks = time.time(), [], "", {}

    def pump(self, seconds):
        end = time.time() + seconds
        while time.time() < end:
            if not select.select([self.fd], [], [], 0.02)[0]:
                continue
            try:
                data = os.read(self.fd, 65536)
            except OSError:
                return False
            if not data:
                return False
            self.rec.append((time.time() - self.start, data))
            self.text += CSI.sub("", data.decode("utf8", "replace"))
        return True

    def type(self, s):
        for ch in s:
            os.write(self.fd, ch.encode())
            self.pump(0.06)

    def wait(self, pattern, since, seconds):
        end = time.time() + seconds
        while time.time() < end:
            if re.search(pattern, self.text[since:]):
                return
            if not self.pump(0.2):
                break
        raise SystemExit(f"never saw {pattern!r}:\n{self.text[-1500:]}")

    def mark(self, name):
        self.marks[name] = time.time() - self.start
        print(f"{name} {self.marks[name]:.1f}", flush=True)


def record(d):
    work = os.path.join(d, "work")
    os.makedirs(work, exist_ok=True)
    if os.listdir(work):
        raise SystemExit(f"{work} is not empty: its runs would show in the demo")
    s = Session(work)
    s.pump(3)
    s.mark("start")
    s.type("/mode quick")
    s.pump(1)
    s.type("\r")
    s.pump(1.5)
    since = len(s.text)
    s.type(QUESTION)
    s.pump(1)
    s.type("\r")
    s.mark("asked")
    # Use a question that draws no clarifying one: those wait for an answer,
    # and the brief never comes.
    s.wait("launch", since, 240)
    s.mark("brief")
    s.pump(4)
    s.type("p")
    s.pump(1)
    since = len(s.text)
    s.type(CHANGE)
    s.pump(1)
    s.type("\r")
    s.mark("refining")
    # A planner that fails keeps the plan and says so, with no refined row.
    s.wait(r"refined  \S|could not plan again", since, 240)
    if "could not plan again" in s.text[since:]:
        raise SystemExit(f"the plan was not refined:\n{s.text[-1500:]}")
    s.mark("refined")
    s.pump(4)
    since = len(s.text)
    s.type("\r")
    s.mark("launched")
    for mark, pattern in (("analyze", "▸ Analyze"), ("check", "▸ Fact-Check"), ("summarize", "▸ Summarize"),
                          ("report", "Ask about this report")):
        s.wait(pattern, since, 900)
        s.mark(mark)
    s.pump(5)
    s.type("\x04")
    s.pump(3)
    s.mark("end")
    try:
        os.kill(s.pid, signal.SIGTERM)
    except OSError:
        pass
    with open(os.path.join(d, "cap.json"), "w") as f:
        json.dump({"marks": s.marks, "rec": [(t, base64.b64encode(b).decode()) for t, b in s.rec]}, f)


def cut(d):
    with open(os.path.join(d, "cap.json")) as f:
        cap = json.load(f)
    rec = [(t, base64.b64decode(b)) for t, b in cap["rec"]]
    marks = cap["marks"]
    # Seconds each stretch of the run is played in, up to the mark named.
    spans, prev = [], 0
    for name, seconds in (("start", 1.5), ("asked", 3.6), ("brief", 0.8), ("refining", 4.0),
                          ("refined", 1.6), ("launched", 3.0), ("analyze", 5.0), ("check", 2.8), ("summarize", 6.5), ("report", 1.6)):
        spans.append((prev, marks[name], seconds))
        prev = marks[name]

    def played(t):
        total = 0
        for a, b, n in spans:
            if t < b:
                return total + (t - a) / (b - a) * n
            total += n
        return total

    # The last alternate screen left is the live frame's. It is looked for in
    # the whole output: one read can end inside the sequence.
    whole, at = b"".join(b for _, b in rec), 0
    left = whole.rindex(LEFT_ALT)
    for end, (t, b) in enumerate(rec):
        if at + len(b) > left:
            rec[end] = (t, b[:left - at])
            break
        at += len(b)
    out, last = [], 0
    for t, b in rec[:end + 1]:
        out.append((played(t) - last, b))
        last = played(t)
    tail = whole[left:]
    lines = [ln.rstrip(b"\r") for ln in tail[len(LEFT_ALT):].split(b"\n")]

    def plain(i):
        return CSI.sub("", lines[i].decode("utf8", "replace"))

    def find(text, start=0):
        for i in range(start, len(lines)):
            if text in plain(i):
                return i
        return -1

    def heading_before(i):
        while not plain(i).strip().startswith("#"):
            i -= 1
        return i

    def table_screen(rule):
        """The first line to show of the table whose header rule is given."""
        # A wrapped cell makes its row, the header's too, several lines; each
        # has the column separators.
        first, end = rule, rule + 1
        while "│" in plain(first - 1):
            first -= 1
        while end < len(lines) and "│" in plain(end):
            end += 1
        heading = heading_before(first)
        return heading if end - heading <= TABLE_ROWS else first

    answer = find("## Answer")
    if answer < 0:
        raise SystemExit("the report has no answer section")
    table = find("┼", answer)  # a run can have none (report_tables: none)
    screen = lambda a, b: CLEAR + b"\r\n".join(lines[a:b])
    out.append((0.1, LEFT_ALT + b"\x1b[?25l" + screen(0, answer)))
    out.append((2.2, screen(answer, answer + 24)))
    if table >= 0:
        table = table_screen(table)
        out.append((5.5, screen(table, table + TABLE_ROWS)))
    out.append((3.2, b"\x1b[0m\x1b[?25h\x1b[?1000l\x1b[?1006l\x1b[?2004l\r\n"))
    with open(os.path.join(d, "demo.tty"), "wb") as f:
        # scriptreplay skips the typescript's first line.
        f.write(b"header\n" + b"".join(b for _, b in out))
    with open(os.path.join(d, "demo.timing"), "w") as f:
        f.writelines(f"{max(t, 0):.6f} {len(b)}\n" for t, b in out)
    print(f"plays {sum(t for t, _ in out):.1f}s")


if __name__ == "__main__":
    if len(sys.argv) != 3 or sys.argv[1] not in ("record", "cut"):
        raise SystemExit(__doc__)
    {"record": record, "cut": cut}[sys.argv[1]](os.path.abspath(sys.argv[2]))
