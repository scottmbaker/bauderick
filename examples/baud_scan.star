# Find the baud rate of a device: try rates until what arrives is text.
#
# The device has to send something by itself or in answer to Enter. On the
# demo device every rate works, so the first one wins. The session keeps the
# last rate tried.

RATES = [115200, 9600, 57600, 38400, 19200, 230400, 460800, 921600, 74880, 4800, 2400, 1200]
LISTEN = 0.8  # seconds at each rate

def readable(data):
    """The share of bytes that are printable text or line ends."""
    good = 0
    for b in data.elems():
        if 32 <= b and b < 127 or b in (9, 10, 13, 27):
            good += 1
    return good / len(data)

def pad(n, width):
    """n as text, with spaces in front to fill the width."""
    return " " * (width - len(str(n))) + str(n)

def scan():
    for rate in RATES:
        term.set_baud(rate)
        term.sleep(0.05)
        term.flush()  # what came in at the old rate says nothing
        term.send("\r")
        data = term.read(timeout=LISTEN)
        if len(data) < 4:
            print(pad(rate, 7), " nothing received")
            continue
        score = readable(data)
        print(pad(rate, 7), " %s%% readable, %d bytes" % (pad(int(score * 100), 3), len(data)))
        if score > 0.9:
            return rate
    return None

if not term.connected():
    term.connect()
found = scan()
if found:
    print("The device talks at", found, "baud.")
else:
    print("No rate gave readable text. Check the wiring, and whether the device sends anything.")
    print("The session is now at", RATES[-1], "baud.")
