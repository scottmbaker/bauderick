# Test a board and report PASS or FAIL, as at the end of a production line. From a
# batch file, the exit code says it too:
#
#     bauderick.exe -profile Board -script production_test.star -exit
#
# Each test is a function that returns None if all is well, or a text that
# says what is wrong. Put your own in and list them in TESTS. These suit the
# demo device, whose control lines behave like a loopback plug.

PROMPT = "demo>"
SETTLE = 0.05  # seconds; a slow USB adapter shows a changed line late

def ask(command, timeout=5):
    """Send a command; return what comes before the prompt, or None."""
    term.flush()  # forget anything left over from before
    term.send_line(command)
    reply = term.expect(PROMPT, timeout=timeout)
    return reply.before if reply else None

def test_answers():
    if ask("") == None:
        return "no prompt"

def test_lines():
    reply = ask("lines 3")
    if reply == None:
        return "no answer"
    count = reply.count("quick brown fox")
    if count != 3:
        return "got %d lines" % count

def test_cts():
    for level in [False, True]:
        term.rts(level)
        term.sleep(SETTLE)
        if term.signals().cts != level:
            return "CTS did not go %s with RTS" % ("on" if level else "off")

TESTS = [
    ("answers at the prompt", test_answers),
    ("reports 3 lines", test_lines),
    ("CTS follows RTS", test_cts),
]

def main():
    if not term.connected():
        term.connect()
    term.sleep(0.5)  # let pass what the device says on connecting
    term.log("Production test, " + time.strftime())  # a note, apart from the results
    started = time.monotonic()
    failures = 0
    for name, test in TESTS:
        problem = test()
        if problem:
            failures += 1
            print("FAIL ", name + ":", problem)
        else:
            print("PASS ", name)
    result = "FAIL (%d of %d)" % (failures, len(TESTS)) if failures else "PASS"
    seconds = int((time.monotonic() - started) * 10) / 10
    print("RESULT:", result, "in", seconds, "s")
    if failures:
        fail("the board has not passed")  # makes the exit code 1

main()
