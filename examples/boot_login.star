# Wait for a board to boot, then log in.
#
# Set the prompts and the account for your board. With the demo device there
# is no login, so the script notices the "demo>" prompt and stops there.

USER = "root"
PASSWORD = "root"
BOOT_TIMEOUT = 60  # seconds

# A shell prompt: "# " or "$ " with nothing after it so far. A plain "# "
# would also be found in the middle of a boot message.
SHELL = term.regex(r"[#$] $")

def login():
    term.send("\r")  # wake a board that has booted already
    # expect() takes a list, and .index says which one was found
    got = term.expect(["login:", "demo>", SHELL], timeout=BOOT_TIMEOUT)
    if got == None:
        fail("no prompt within %d seconds" % BOOT_TIMEOUT)
    if got.index == 1:
        print("This is the demo device; no login is needed.")
        return
    if got.index == 2:
        print("Already logged in.")
        return

    term.send_line(USER)
    got = term.expect(["assword:", SHELL], timeout=10)
    if got != None and got.index == 0:
        term.send_line(PASSWORD)
        got = term.expect(["incorrect", SHELL], timeout=15)
        if got != None and got.index == 0:
            fail("the login was refused")
    if got == None:
        fail("no shell prompt after the login")
    print("Logged in as", USER)

if not term.connected():
    term.connect()
login()
