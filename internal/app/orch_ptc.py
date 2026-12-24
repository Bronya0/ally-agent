"""Ally's persistent Python cell worker. This is NOT a security sandbox."""
import contextlib
import io
import json
import os
import sys
import threading
import traceback

# Keep protocol descriptors separate from process stdio. Native extensions and
# Python's original sys.__stdout__ must never corrupt JSON framing. This is
# ordinary IO plumbing, not OS access confinement; Python print is captured
# by the per-cell redirect below. There is no interactive stdin in a cell.
wire_in = os.fdopen(os.dup(sys.stdin.fileno()), "rb")
wire_out = os.fdopen(os.dup(sys.stdout.fileno()), "wb")
with open(os.devnull, "r+b", buffering=0) as null:
    os.dup2(null.fileno(), sys.stdin.fileno())
    os.dup2(null.fileno(), sys.stdout.fileno())
LIMIT = 12 * 1024


def send(msg):
    wire_out.write((json.dumps(msg, ensure_ascii=True, allow_nan=False) + "\n").encode("ascii"))
    wire_out.flush()


def receive():
    line = wire_in.readline()
    if not line:
        raise EOFError("Ally disconnected")
    return json.loads(line.decode("utf-8"))


class Output(io.TextIOBase):
    def __init__(self):
        self.value = bytearray()
        self.truncated = False

    def write(self, s):
        # Byte budget, not character count; never emit a partial UTF-8 character.
        if not self.truncated:
            room = LIMIT - len(self.value)
            raw = s[:room + 1].encode("utf-8", errors="replace")
            self.value.extend(raw[:room])
            self.truncated = len(raw) > room
        return len(s)

    def result(self):
        marker = b"\n[output truncated]"
        raw = self.value[:LIMIT - len(marker)] if self.truncated else self.value
        return raw.decode("utf-8", errors="ignore") + (marker.decode() if self.truncated else "")


# A cell owns one synchronous protocol lane. tools.parallel is the supported
# way to overlap independent operations on the host. Python compute threads
# may exist, but cannot interleave wire requests or outlive a cell as SDK jobs.
cell_thread = threading.get_ident()
in_cell = False


class Tools:
    def require_current_cell(self):
        if not in_cell or threading.get_ident() != cell_thread:
            raise RuntimeError("SDK calls require the active main cell thread; use tools.parallel for concurrent operations")

    def call(self, name, args=None, **kwargs):
        if args is not None and kwargs:
            raise TypeError("pass an argument dict or keyword arguments, not both")
        return self.parallel([{"name": name, "args": args if args is not None else kwargs}])[0]

    def parallel(self, calls):
        self.require_current_cell()
        batch = []
        for entry in calls:
            if isinstance(entry, (tuple, list)) and len(entry) == 2:
                name, args = entry
            elif isinstance(entry, dict):
                name, args = entry.get("name"), entry.get("args", {})
            else:
                raise TypeError("parallel entries must be (name, args) or a name/args dict")
            if not isinstance(name, str) or not name or not isinstance(args, dict):
                raise TypeError("tool name must be a nonempty string and args a dict")
            batch.append({"name": name, "args": args})
        if not batch:
            return []
        send({"type": "tools", "calls": batch})
        reply = receive()
        if reply.get("error"):
            raise RuntimeError(reply["error"])
        return reply["results"]

    def describe(self, *names):
        self.require_current_cell()
        if not names or any(not isinstance(n, str) or not n for n in names):
            raise TypeError("describe requires one or more exact tool names")
        send({"type": "describe", "names": names})
        reply = receive()
        if reply.get("error"):
            raise RuntimeError(reply["error"])
        return reply["definitions"]

    def __getattr__(self, name):
        if name.startswith("_"):
            raise AttributeError(name)
        return lambda args=None, **kwargs: self.call(name, args, **kwargs)


def inspect(*values):
    for value in values:
        print(json.dumps(value, ensure_ascii=False, default=str))


# The bridge itself is session-stable: saved functions or bound methods can
# call the current cell's tool allowlist through the same SDK object.
sdk = Tools()
namespace = {"__name__": "__ally_ptc__", "inspect": inspect}
send({"type": "ready"})
while True:
    try:
        request = receive()
    except EOFError:
        break
    in_cell = True
    namespace.update({"tools": sdk, "inspect": inspect})
    capture = Output()
    error = ""
    with contextlib.redirect_stdout(capture), contextlib.redirect_stderr(capture):
        try:
            exec(compile(request["code"], "<ally-ptc>", "exec"), namespace, namespace)
        except BaseException:
            error = traceback.format_exc(limit=5).encode("utf-8", errors="replace")[-LIMIT:].decode("utf-8", errors="ignore")
    in_cell = False
    send({"type": "done", "output": capture.result(), "error": error})
