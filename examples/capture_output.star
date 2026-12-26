# Send a command and get its output as a list of lines.
#
# command() is the helper to copy into your own scripts. Set PROMPT to what
# your device prints when it is ready for the next command.

PROMPT = "demo>"

def plain(text):
    """Take out the escape sequences that set colours."""
    parts = text.split("\x1b[")
    return parts[0] + "".join([p.lstrip("0123456789;")[1:] for p in parts[1:]])

def command(text, timeout=5):
    """Send a command and return the lines of its output."""
    term.flush()  # forget anything left over from before
    term.send_line(text)
    reply = term.expect(PROMPT, timeout=timeout)
    if reply == None:
        fail("no %r prompt within %s seconds of sending %r" % (PROMPT, timeout, text))
    lines = plain(reply.before).replace("\r", "").split("\n")
    # The first line is the echo of the command, and the last is whatever
    # comes before the prompt on its line.
    return lines[1:-1]

if not term.connected():
    term.connect()
term.sleep(0.5)  # let pass what the device says on connecting

numbered = command("lines 12")
print("%d lines, the last of them: %s" % (len(numbered), numbered[-1]))

print("The device knows these commands:")
for line in command("help"):
    print("  ", line.split()[0])
