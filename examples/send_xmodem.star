# Tell the device to receive a file, then send it with XMODEM.
#
# Set the command and file for your device. A relative path starts at the
# folder of this script.

COMMAND = "rx firmware.bin"  # "loadx" in U-Boot, for example
FILE = "firmware.bin"
PROTOCOL = "xmodem-crc"  # or xmodem, xmodem-1k, ymodem, zmodem
PROMPT = "$ "

# A receiver asks for the file with a "C" on a line of its own, and nothing
# after it, or with the control character NAK (15 hex) if it knows only the
# simple checksum.
READY = term.regex(r"[\r\n]C+$|\x15")
REFUSED = term.regex(r"(?i)(not found|unknown|error)[^\r\n]*[\r\n]")

def main():
    if not term.connected():
        term.connect()
    term.sleep(0.5)  # let a greeting pass
    term.flush()
    term.send_line(COMMAND)
    got = term.expect([READY, REFUSED], timeout=10)
    if got == None:
        print("The device did not start to receive.")
        return
    if got.index == 1:
        print("The device said:", got.match.strip())
        return

    # send_file() waits for the receiver to ask again, which some do only
    # after 10 seconds. If it fails, the script ends here with the reason.
    start = time.monotonic()
    term.send_file(FILE, protocol=PROTOCOL)
    print("Sent %s in %d seconds" % (FILE, int(time.monotonic() - start)))
    if term.expect(PROMPT, timeout=10) == None:
        print("The transfer ended, but the prompt did not come back.")

main()
