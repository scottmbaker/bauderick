# Scripting

A script sends to the device in a tab, waits for its replies and acts on them.
Scripts are text files, usually named `*.star`, in Starlark, a dialect of Python.

- [Running a script](#running-a-script)
- [The language](#the-language)
- [What a script receives](#what-a-script-receives)
- [term: the session](#term-the-session)
- [time](#time)
- [Hex and checksums](#hex-and-checksums)
- [help, json, math and struct](#help-json-math-and-struct)
- [When something fails](#when-something-fails)
- [Limits](#limits)
- [What a script cannot do](#what-a-script-cannot-do)
- [Worked examples](#worked-examples)

## Running a script

**From the menu.** **Script > Run Script** asks for a file and runs it in the
current tab. **Run Again** repeats it, and **Recent Scripts** lists the last nine.
**Stop Script** ends a script at any point, also while it waits. One script can
run in each tab at a time, and not during a file transfer.

**In the console.** **Script > Script Console** opens a pane that shows what
scripts print. It has a prompt for single lines: type `term.send_line("help")`, or
`help()` for a list of functions. An expression shows its value, which is also
kept in the variable `_`. A block such as `for` or `def` goes on over several lines
and ends with an empty one. Variables last as long as the tab; script files do not
see them, nor they those of a script file. Double-click an error message to open
the script in an editor.

**From the command line.** `-script FILE` runs a script as soon as the session has
connected, and `-exit` closes the program when the script ends, with an exit code
that tells how it went. This batch file tests a board with the saved session
"Board":

```bat
@echo off
bauderick.exe -profile Board -script test.star -exit > result.txt 2> problem.txt
if errorlevel 2 goto usage
if errorlevel 1 goto failed
echo PASS
exit /b 0

:failed
echo FAIL
type problem.txt
exit /b 1

:usage
echo The command line is wrong:
type problem.txt
exit /b 2
```

What the script prints goes to `result.txt`, and the reason of a failure to
`problem.txt`. [command-line.md](command-line.md) has the details.

A script file begins afresh each time: it has no variables from an earlier run,
and it has received nothing yet.

## The language

Starlark looks like Python and most short Python scripts need few changes. The
[specification](https://github.com/google/starlark-go/blob/master/doc/spec.md) has
every detail.

Standard Starlark leaves these out, but they work here:

- `while` loops
- `if`, `for` and `while` at the top level of a file, outside any function
- assigning to a global variable again
- recursion
- sets, made with `set([1, 2])`

These differ from Python:

| Python | Here |
|---|---|
| `import`, `load` | not available; `math`, `json` and `time` are always there |
| `try`, `except`, `raise` | not available; an error ends the script, and `fail("reason")` causes one |
| `class` | not available; use a dict or `struct(...)` |
| `with`, `assert`, `del`, `yield`, `global` | not available |
| `x is None` | `x == None` |
| `f"{x} V"` | `"%s V" % x` or `"{} V".format(x)` |
| `"%5d"`, `"%.2f"`, `"{:>5}"` | no widths or precisions; the codes are `%s %r %d %x %X %o %e %f %g %c %%` |
| `2 ** 3` | `1 << 3`, or `math.pow(2, 3)` |
| `1 < x < 9` | `1 < x and x < 9` |
| `{1, 2}` | `set([1, 2])` |
| `for c in "text"` | `for c in "text".elems()` |
| `print(x, end="")` | `print` always ends the line; it has `sep=" "` |
| `"\xff"` | `b"\xff"`; in a string, `\x` goes up to `7F` only |

A function can read global variables but not assign to them. A list cannot be
changed while a loop goes through it.

These functions and constants of Starlark are available:

`None`, `True`, `False`, `abs`, `all`, `any`, `bool`, `bytes`, `chr`, `dict`, `dir`,
`enumerate`, `fail`, `float`, `getattr`, `hasattr`, `hash`, `int`, `len`, `list`,
`max`, `min`, `ord`, `print`, `range`, `repr`, `reversed`, `set`, `sorted`, `str`,
`tuple`, `type`, `zip`

Its values have these methods:

| Type | Methods |
|---|---|
| string | `capitalize`, `codepoint_ords`, `codepoints`, `count`, `elem_ords`, `elems`, `endswith`, `find`, `format`, `index`, `isalnum`, `isalpha`, `isdigit`, `islower`, `isspace`, `istitle`, `isupper`, `join`, `lower`, `lstrip`, `partition`, `removeprefix`, `removesuffix`, `replace`, `rfind`, `rindex`, `rpartition`, `rsplit`, `rstrip`, `split`, `splitlines`, `startswith`, `strip`, `title`, `upper` |
| bytes | `elems` |
| list | `append`, `clear`, `extend`, `index`, `insert`, `pop`, `remove` |
| dict | `clear`, `get`, `items`, `keys`, `pop`, `popitem`, `setdefault`, `update`, `values` |
| set | `add`, `clear`, `difference`, `discard`, `intersection`, `issubset`, `issuperset`, `pop`, `remove`, `symmetric_difference`, `union`, `update` |

### Strings and bytes

A string is text in UTF-8, and `bytes` holds any byte values: `b"\x02\xff"`,
`bytes([2, 255])` or `unhex("02 ff")`. `b"AB"[0]` is a one-byte `bytes` value; use
`data.elems()` to go through the bytes as integers.

`term.expect` and `term.read_line` return strings, which keep the bytes exactly as
they came even if they are not valid UTF-8. `term.read` returns `bytes`. For binary
data use `term.read`, or pass the string to `hex`, `crc16`, `crc32` or `checksum`.

## What a script receives

A script receives a copy of what the device sends from the moment the script
starts. The terminal shows the same data as always.

- What arrived before the start is not there. With `-script` the script starts just
  after connecting, when the device may be in the middle of a greeting: pause with
  `term.sleep`, call `term.flush()`, then send something and wait for the reply. What
  is on the screen can be had with `term.screen_text()`.
- `term.expect`, `term.read` and `term.read_line` take data out of the buffer in
  the order it came. What they do not take stays for the next call.
- Up to 1 MB that has not been taken is kept. Beyond that the oldest is lost.
- The data is raw. It has the echo of what was sent, if the device echoes, and the
  escape sequences that set colours.
- Losing the connection is not an error for these functions: they wait on until
  their timeout. Sending without a connection is an error.
- The console prompt is one long script in this respect: it keeps what arrives from
  the first line typed on, so that one line can send and the next read the reply.

Timeouts and pauses are in seconds and may have a fraction. `timeout=0` looks only
at what has arrived already, and `timeout=None` waits for ever.

## term: the session

### `term.send(data)`

Sends a string, as UTF-8, or bytes exactly as given. No line end is added. Returns
`None` at once, before the data has gone out. Fails if there is no connection. The
character and line delays of the session apply.

### `term.send_line(text, end="\r")`

Sends `text` followed by `end`. The default is what the Enter key of most terminals
sends. Use `end="\r\n"` or `end="\n"` for devices that want it; the "Enter sends"
setting of the session has no effect here.

### `term.send_bytes(b)`

Sends bytes, or a list of integers from 0 to 255. Fails if a value is out of range.

### `term.expect(pattern, timeout=10)`

Waits until `pattern` arrives. `pattern` is a string, bytes, a `term.regex`, or a list
of these, of which the one that begins earliest in the data counts, or the first in
the list if two begin at the same place. Upper and lower case differ. Returns a
struct:

| Field | Meaning |
|---|---|
| `.index` | which pattern of the list it was, from 0; 0 if there is no list |
| `.match` | the text that matched |
| `.before` | everything that came before it |
| `.groups` | a tuple with the groups of a regular expression; `None` for one that took no part |

The data up to the end of the match is taken out of the buffer. Returns `None` if
the timeout passes, and then takes nothing out.

### `term.regex(pattern)`

Makes a regular expression for `term.expect`, in
[RE2 syntax](https://github.com/google/re2/wiki/Syntax). Write it as a raw string:
`term.regex(r"V(\d+)\.(\d+)[\r\n]")`. It fails if the syntax is wrong.

It matches as soon as the data so far allows: `\d+` can match the first digit of
a number of which the rest is still on its way. End the pattern with something that
follows, such as `[\r\n]`. `$` means the end of what has arrived so far. For bytes
above 7F, use `b"..."` in `term.expect` instead.

### `term.read(timeout=1, max=4096)`

Collects bytes until `max` of them have arrived or the timeout has passed, and returns
them as bytes, `b""` if there were none. It waits for the whole timeout unless `max` is
reached. `max` can be 1 to 1048576.

### `term.read_line(timeout=10)`

Returns the next line as a string, without its end, which can be CR, LF or CR LF.
Returns `None` if no complete line arrives in time; the part that did arrive stays for
the next call. An empty line is `""`, so test for `None` with `line == None`.

### `term.flush()`

Discards what has arrived and has not been read.

### `term.sleep(seconds)`

Pauses the script. `time.sleep` is the same.

### `term.dtr(on)`

Raises DTR for `True` or 1 and lowers it for `False` or 0. It waits until what was sent
before has gone out. It fails if the session has no control lines, as with raw TCP and
Telnet, if there is no connection, or if the data sent before is still held up
after 30 seconds.

### `term.rts(on)`

The same for RTS.

### `term.send_break(ms=250)`

Holds a break condition for 1 to 60000 milliseconds and returns when it has ended. It
waits for the data sent before, and fails, as `term.dtr` does.

### `term.signals()`

Reads the input lines and returns a struct with `.cts`, `.dsr`, `.dcd` and `.ri`, each
`True` or `False`. Fails as `term.dtr` does. After the script changes an output that is
wired to an input, give the adapter some 50 ms before reading.

### `term.set_baud(n)`

Changes the baud rate after what was sent before has gone out, without closing the
port. Without a connection it sets the rate for the next one. Fails if the driver
refuses the rate. The new rate stays set in the session after the script has ended. On
a network session it has no effect.

### `term.connect()`

Opens the connection of the tab and waits until it is up. Does nothing if it is open
already. Fails if that is not possible or takes more than 15 seconds.

### `term.disconnect()`

Closes the connection after what was sent before has gone out, or after 30 seconds if it
is held up.

### `term.connected()`

Returns `True` if the connection is open, otherwise `False`.

### `term.screen_text()`

Returns the text on the screen as one string, each row ending in `"\n"` and without the
blanks at its end. It does not include the scrollback.

### `term.log(text)`

Prints a note in the console, dimmer than what `print` shows. `text` can be any value.
The note does not go to the log file of the session, nor to standard output.

### `term.send_file(path, protocol="xmodem")`

Sends a file and returns when the device has it. The protocols are `"xmodem"` (128-byte
blocks with a checksum), `"xmodem-crc"`, `"xmodem-1k"`, `"ymodem"` and `"zmodem"`; case
does not matter. A relative path starts at the folder of the script. For the console
prompt that is the folder of the last script. Write a path with `/`, or as a raw
string: `r"C:\fw\boot.bin"`.

It fails if the file cannot be read, if the device does not begin within a minute or
gives up, or if the connection is lost. Transfers need 8 data bits, and XMODEM and
YMODEM cannot be used with XON/XOFF flow control. While a transfer runs, the script
receives nothing else.

### `term.receive_file(path, protocol="xmodem")`

Receives and returns a list with the paths of the files written. An existing file is
never overwritten. The protocols, relative paths and failures are those of
`term.send_file`.

- XMODEM sends no file name: the file gets the name in `path`, or, if that exists,
  one with a number, such as `dump-1.bin`. The file can end in up to 127 bytes (1023
  with 1 KB blocks) of padding with the value 1A hex.
- YMODEM and ZMODEM send names. If `path` is a folder that exists, the files go there
  under these names. Otherwise a single file is given the name in `path`. If a file
  of that name exists, or if several files arrive, they keep the names that were
  sent, in the same folder.

Use the list that is returned to find out where the files are.

## time

### `time.now()`

Returns the seconds since 1970 as a float.

### `time.monotonic()`

Returns the seconds on a clock that is never set back or forward. Use the difference of
two calls to measure how long something took.

### `time.sleep(seconds)`

Pauses the script.

### `time.strftime(format="%Y-%m-%d %H:%M:%S", seconds=None)`

Returns a time as text, in local time. `seconds` counts from 1970, as `time.now()` does;
`None` means now. An unknown code is an error. The codes are:

| Code | Meaning |
|---|---|
| `%Y` `%y` | year, with four or two digits |
| `%m` `%B` `%b` | month as a number, name or short name |
| `%d` `%j` | day of the month, day of the year |
| `%A` `%a` | day of the week, name or short name |
| `%H` `%I` `%p` | hour from 00 to 23, hour from 01 to 12, AM or PM |
| `%M` `%S` `%f` | minute, second, microsecond (6 digits) |
| `%z` `%Z` | time zone as an offset such as -0800, or as a name |
| `%%` | a percent sign |

## Hex and checksums

In these functions `data` is a string, bytes or a list of integers from 0 to 255.

### `hex(data)`

Returns the bytes as text: `hex("A\r")` is `"41 0D"`. For a number use `"%x" % n`.

### `unhex(text)`

Returns bytes: `unhex("1b 5b")` is `b"\x1b["`. Blanks, commas, colons, semicolons and
hyphens may separate the values, and each may have `0x` in front or `h` behind. A
single digit is a byte. A longer group must have an even number of digits. Anything
else is an error.

### `crc16(data, poly=0x1021, init=0)`

Returns a 16-bit CRC as an integer, computed from the high bit down without a final
inversion. The defaults give the CRC of XMODEM. `init=0xFFFF` gives the one often
called CRC-16/CCITT-FALSE. CRCs that work from the low bit up, such as that of Modbus,
cannot be had this way.

### `crc32(data)`

Returns the CRC-32 of ZIP and Ethernet as an integer.

### `checksum(data)`

Returns the sum of all bytes, modulo 256.

## help, json, math and struct

### `help(item=None)`

Prints a description of `item`: a function or module of this page, or its name as a
string. `help()` prints all of them. For a function of the script it prints the
docstring.

### Others

| Name | Meaning |
|---|---|
| `struct(a=1, b="x")` | makes a value with the fields `.a` and `.b` |
| `json.encode(x)` | returns a value as JSON text |
| `json.encode_indent(x, prefix="", indent="\t")` | the same over several lines |
| `json.decode(text)` | returns the value of JSON text; fails if it is wrong, or returns `default=` if that is given |
| `json.indent(text, prefix="", indent="\t")` | spreads JSON text over several lines |
| `math` | `math.pi`, `math.e` and the functions `acos`, `acosh`, `asin`, `asinh`, `atan`, `atan2`, `atanh`, `ceil`, `copysign`, `cos`, `cosh`, `degrees`, `exp`, `fabs`, `floor`, `gamma`, `hypot`, `log`, `mod`, `pow`, `radians`, `remainder`, `round`, `sin`, `sinh`, `sqrt`, `tan`, `tanh` |

`math.ceil` and `math.floor` return an integer, the other functions a float. `math.log(x, base)`
is the natural logarithm if `base` is left out. Angles are in radians.

## When something fails

An error ends the script. The console shows the message in red, with the line of the
script. A script cannot catch an error, so check first what can be checked:
`term.connected()`, or the `None` that `term.expect` returns.

`fail("no prompt")` ends the script with an error of its own. Use it whenever the
script has not done its job, since that is what makes the exit code 1 with `-exit`.
Only printing "FAIL" leaves it at 0.

There is no function that ends a script early without an error. Put the work into a
function and return from it.

A timeout is not an error: `term.expect` and `term.read_line` return `None`, and the next
line runs.

## Limits

A script can run for any length of time. These limits keep a mistake from using up
the memory of the machine; what exceeds one is an error.

- One operation can make a string or bytes of at most 64 MB, or a list or tuple of at
  most 10 million items.
- A product of integers can have about 8 million bits, but an integer of more than
  100,000 digits cannot be turned into text or read from it.
- Values nested more than 1000 levels deep cannot be turned into text or JSON. JSON
  text to decode can be 8 MB long.
- A script that makes the program use 512 MB more memory than before is stopped.
- The console keeps about the last 400,000 characters. If a script prints faster than
  the console can show, it leaves lines out and says how many. Redirected output is
  complete.

## What a script cannot do

- Read or write files, other than with `term.send_file` and `term.receive_file`. To keep
  results, print them and [redirect the output](command-line.md#output).
- Reach the network, other programs, environment variables or arguments.
- Ask the user something, or show a dialog.
- Use another tab, or open a session other than its own.
- Change settings other than the baud rate, DTR and RTS.
- Load another script. Copy the functions that you need.

## Worked examples

These run on the demo device: `bauderick.exe -demo -script FILE`. The folder
[examples](../examples) has longer ones.

### Send a command and check the reply

```python
PROMPT = "demo>"

def ask(command, timeout=5):
    """Send a command and return what comes before the next prompt."""
    term.flush()  # forget what is left of earlier replies
    term.send_line(command)
    reply = term.expect(PROMPT, timeout=timeout)
    if reply == None:
        fail("no prompt within %d seconds of sending %r" % (timeout, command))
    return reply.before

term.sleep(0.5)  # let pass what the device says on connecting
found = ask("lines 5").count("quick brown fox")
if found != 5:
    fail("%d lines instead of 5" % found)
print("PASS")
```

### Record the control lines as CSV

Start it with `-exit > lines.csv` to get a file.

```python
SAMPLES = 5
INTERVAL = 0.2  # seconds

print("time,cts,dsr,dcd,ri")
for n in range(SAMPLES):
    s = term.signals()
    levels = ["1" if on else "0" for on in [s.cts, s.dsr, s.dcd, s.ri]]
    print(",".join([time.strftime("%H:%M:%S.%f")] + levels))
    term.sleep(INTERVAL)
```

### Send a frame and check the CRC of the answer

This one needs a device that answers with STX, a length, that many bytes, and a CRC-16
with the high byte first. The demo device does not.

```python
def request(payload):
    """Send a frame and return the payload of the answer."""
    body = [len(payload)] + list(payload.elems())
    crc = crc16(body)
    term.flush()
    term.send_bytes([0x02] + body + [crc >> 8, crc & 0xFF])
    if term.expect(b"\x02", timeout=2) == None:
        fail("no answer")
    size = term.read(timeout=1, max=1)
    if len(size) == 0:
        fail("the answer ends after STX")
    count = list(size.elems())[0]
    rest = term.read(timeout=1, max=count + 2)
    if len(rest) != count + 2:
        fail("the answer is too short: " + hex(rest))
    data = list(rest.elems())
    if crc16([count] + data[:-2]) != data[-2] << 8 | data[-1]:
        fail("bad CRC in " + hex(rest))
    return rest[:-2]

print("version", hex(request(unhex("10 01"))))
```
