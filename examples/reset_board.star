# Reset a board with its DTR and RTS lines and show the boot banner.
#
# This suits boards where RTS drives reset and DTR the boot select pin, as
# on many boards with a USB serial chip. Set BOOT_LOADER to True to stop in
# the boot loader instead of running the program.
#
# The demo device has no reset, so nothing arrives and the script says so.

BOOT_LOADER = False
LISTEN = 10  # seconds at most, for a board that never stops talking

def reset():
    term.dtr(False)
    term.rts(True)  # in reset
    term.sleep(0.1)
    if BOOT_LOADER:
        term.dtr(True)  # boot select held
    term.rts(False)  # out of reset
    term.sleep(0.05)
    term.dtr(False)

def banner():
    """The lines that arrive until the board pauses."""
    lines = []
    end = time.monotonic() + LISTEN
    while time.monotonic() < end:
        line = term.read_line(timeout=1.5)
        if line == None:
            break
        lines.append(line)
    return lines

if not term.connected():
    term.connect()
term.sleep(1)  # let pass what the board says before the reset
term.flush()
reset()
lines = banner()
if lines:
    print("Boot banner, %d lines:" % len(lines))
    for line in lines:
        print("   ", line)
else:
    print("The board sent nothing after the reset.")
s = term.signals()
print("CTS %s, DSR %s, DCD %s, RI %s" % (s.cts, s.dsr, s.dcd, s.ri))
