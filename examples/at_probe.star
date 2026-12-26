# Ask a modem or radio module about itself with AT commands.
#
# The demo device does not know them; there the replies show its answer.

COMMANDS = [
    ("Attention", "AT"),
    ("Maker", "AT+CGMI"),
    ("Model", "AT+CGMM"),
    ("Firmware", "AT+CGMR"),
    ("Signal", "AT+CSQ"),
]

def ask(command, timeout=2):
    """Send a command and return (ok, the lines of its reply)."""
    term.flush()  # forget anything left over from before
    term.send_line(command)
    lines = []
    end = time.monotonic() + timeout
    while time.monotonic() < end:
        line = term.read_line(timeout=0.5)
        if line == None:  # nothing yet
            continue
        line = line.strip()
        if line == "" or line.endswith(command):  # the echo of the command
            continue
        if line == "OK":
            return True, lines
        lines.append(line)
        if line.startswith(("ERROR", "+CME ERROR", "unknown command")):
            break
    return False, lines or ["no answer"]

if not term.connected():
    term.connect()
for name, command in COMMANDS:
    ok, lines = ask(command)
    print("%s: %s %s" % (name, "ok" if ok else "FAILED", " / ".join(lines)))
